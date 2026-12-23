package rawstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// A packed file is a row of zstd frames, each with packFrame bytes of the
// original, and a table of their sizes at the end. It follows the seekable
// format of the zstd project, so "zstd -d" opens the file and a range needs
// only the frames it touches.
const (
	packExt    = ".zst"
	packFrame  = 256 << 10
	packMemory = 4 << 20 // packed files up to this size stay in memory

	tableMagic = 0x184D2A5E
	footMagic  = 0x8F92EAB1
	footSize   = 9
	tailGuess  = 32 << 10 // read at once, and enough for the table of 1 GB
)

// ErrDamaged says that a packed file cannot be opened anymore.
var ErrDamaged = errors.New("the packed file is damaged")

var (
	encoders = sync.Pool{New: func() any {
		e, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
		return e
	}}
	decoders = sync.Pool{New: func() any {
		d, _ := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		return d
	}}
)

// spool holds what is written to it, on disk once it is large.
type spool struct {
	mem  bytes.Buffer
	file *os.File
	size int64
}

func (s *spool) Write(p []byte) (int, error) {
	s.size += int64(len(p))
	if s.file == nil {
		if s.mem.Len()+len(p) <= packMemory {
			return s.mem.Write(p)
		}
		var err error
		if s.file, err = os.CreateTemp("", "prosa-raw-*"); err != nil {
			return 0, spoolTrouble(err)
		}
		_ = os.Remove(s.file.Name()) // gone when it is closed, also after a crash
		if _, err := s.file.Write(s.mem.Bytes()); err != nil {
			return 0, spoolTrouble(err)
		}
		s.mem = bytes.Buffer{}
	}
	n, err := s.file.Write(p)
	return n, spoolTrouble(err)
}

func spoolTrouble(err error) error {
	if err == nil {
		return nil
	}
	if p := AsProblem(newFolder(os.TempDir()).explain(err)); p.Kind != Other {
		return p
	}
	return fmt.Errorf("write a temporary file: %w", err)
}

// Reader starts at the first byte each time it is called.
func (s *spool) Reader() io.ReadSeeker {
	if s.file == nil {
		return bytes.NewReader(s.mem.Bytes())
	}
	return io.NewSectionReader(s.file, 0, s.size)
}

func (s *spool) Close() {
	if s.file != nil {
		_ = s.file.Close()
	}
}

// pack writes the packed form of r to w.
func pack(w io.Writer, r io.Reader) error {
	enc := encoders.Get().(*zstd.Encoder)
	defer encoders.Put(enc)
	var table []byte
	frames := uint32(0)
	buf, out := make([]byte, packFrame), []byte(nil)
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			out = enc.EncodeAll(buf[:n], out[:0])
			if _, err := w.Write(out); err != nil {
				return err
			}
			table = binary.LittleEndian.AppendUint32(table, uint32(len(out)))
			table = binary.LittleEndian.AppendUint32(table, uint32(n))
			frames++
		}
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	foot := binary.LittleEndian.AppendUint32(nil, tableMagic)
	foot = binary.LittleEndian.AppendUint32(foot, uint32(len(table)+footSize))
	foot = append(foot, table...)
	foot = binary.LittleEndian.AppendUint32(foot, frames)
	foot = append(foot, 0)
	foot = binary.LittleEndian.AppendUint32(foot, footMagic)
	_, err := w.Write(foot)
	return err
}

type packedFrame struct{ at, size, rawAt, rawSize int64 }

// packTable reads where the frames of a packed file are.
func packTable(ctx context.Context, b Backend, key string) (frames []packedFrame, total int64, err error) {
	size, err := b.Size(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	tail, err := readRange(ctx, b, key, max(0, size-tailGuess), min(size, tailGuess))
	if err != nil {
		return nil, 0, err
	}
	if len(tail) < footSize || binary.LittleEndian.Uint32(tail[len(tail)-4:]) != footMagic {
		return nil, 0, ErrDamaged
	}
	n := int64(binary.LittleEndian.Uint32(tail[len(tail)-footSize:]))
	length := n*8 + footSize
	if length+8 > size {
		return nil, 0, ErrDamaged
	}
	if length > int64(len(tail)) {
		if tail, err = readRange(ctx, b, key, size-length, length); err != nil {
			return nil, 0, err
		}
	}
	table := tail[int64(len(tail))-length:]
	at := int64(0)
	for i := range n {
		f := packedFrame{at: at, rawAt: total, size: int64(binary.LittleEndian.Uint32(table[i*8:])), rawSize: int64(binary.LittleEndian.Uint32(table[i*8+4:]))}
		at, total = at+f.size, total+f.rawSize
		if f.rawSize > packFrame {
			return nil, 0, ErrDamaged
		}
		frames = append(frames, f)
	}
	if at != size-length-8 {
		return nil, 0, ErrDamaged
	}
	return frames, total, nil
}

func readRange(ctx context.Context, b Backend, key string, offset, length int64) ([]byte, error) {
	rc, err := b.Open(ctx, key, offset, length)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	buf := make([]byte, length)
	if _, err := io.ReadFull(rc, buf); err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return buf, nil
}

// openPacked reads a range of the original.
func openPacked(ctx context.Context, b Backend, key string, offset, length int64) (io.ReadCloser, int64, error) {
	frames, total, err := packTable(ctx, b, key)
	if err != nil {
		return nil, 0, err
	}
	end := total
	if length >= 0 {
		end = min(total, offset+length)
	}
	first, last := -1, 0
	for i, f := range frames {
		if f.rawAt < end && f.rawAt+f.rawSize > offset {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return io.NopCloser(bytes.NewReader(nil)), total, nil
	}
	from := frames[first].at
	src, err := b.Open(ctx, key, from, frames[last].at+frames[last].size-from)
	if err != nil {
		return nil, 0, err
	}
	return &unpacker{src: src, frames: frames[first : last+1], skip: offset - frames[first].rawAt, left: end - offset}, total, nil
}

type unpacker struct {
	src        io.ReadCloser
	frames     []packedFrame
	skip, left int64
	buf        []byte
}

func (u *unpacker) Read(p []byte) (int, error) {
	for len(u.buf) == 0 {
		if len(u.frames) == 0 || u.left <= 0 {
			return 0, io.EOF
		}
		f := u.frames[0]
		u.frames = u.frames[1:]
		in := make([]byte, f.size)
		if _, err := io.ReadFull(u.src, in); err != nil {
			return 0, err
		}
		dec := decoders.Get().(*zstd.Decoder)
		out, err := dec.DecodeAll(in, make([]byte, 0, f.rawSize))
		decoders.Put(dec)
		if err != nil || int64(len(out)) != f.rawSize {
			return 0, ErrDamaged
		}
		out = out[u.skip:]
		u.skip = 0
		u.buf = out[:min(int64(len(out)), u.left)]
		u.left -= int64(len(u.buf))
	}
	n := copy(p, u.buf)
	u.buf = u.buf[n:]
	return n, nil
}

func (u *unpacker) Close() error { return u.src.Close() }

// hashing counts and hashes what goes through it.
type hashing struct {
	hash.Hash
	n int64
}

func newHashing() *hashing { return &hashing{Hash: sha256.New()} }

func (h *hashing) Write(p []byte) (int, error) {
	h.n += int64(len(p))
	return h.Hash.Write(p)
}

func (h *hashing) Hex() string { return hex.EncodeToString(h.Sum(nil)) }
