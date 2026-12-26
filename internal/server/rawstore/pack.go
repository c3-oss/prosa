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
// only the frames it touches. docs/architecture/storage.md says why frames are
// this long.
const (
	packExt    = ".zst"
	packFrame  = 16 << 20
	packLeast  = 256 << 10 // only the last frame of a file may have less
	packMemory = 4 << 20   // packed files up to this size stay in memory

	tableMagic = 0x184D2A5E
	footMagic  = 0x8F92EAB1
	footSize   = 9
	tailGuess  = 4 << 10 // read at once, and enough for the table of 8 GB
)

// ErrDamaged says that a packed file cannot be opened anymore.
var ErrDamaged = errors.New("the packed file is damaged")

var (
	encoders = sync.Pool{New: func() any {
		e, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
			zstd.WithWindowSize(packFrame), zstd.WithLowerEncoderMem(true))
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

// pack writes the packed form of r to w. It fails when r does not have size bytes.
func pack(w io.Writer, r io.Reader, size int64) error {
	enc := encoders.Get().(*zstd.Encoder)
	defer func() {
		enc.Reset(nil)
		encoders.Put(enc)
	}()
	var table []byte
	frames := uint32(0)
	for ; size > 0; frames++ {
		n := min(size, packFrame)
		out := counted{Writer: w}
		enc.ResetContentSize(&out, n) // or reading a small file takes the memory of a large one
		if _, err := io.CopyN(enc, r, n); err == io.EOF {
			return errOther
		} else if err != nil {
			return err
		}
		if err := enc.Close(); err != nil {
			return err
		}
		table = binary.LittleEndian.AppendUint32(table, uint32(out.n))
		table = binary.LittleEndian.AppendUint32(table, uint32(n))
		size -= n
	}
	if _, err := io.CopyN(io.Discard, r, 1); err != io.EOF {
		return cmpErr(err, errOther)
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

type counted struct {
	io.Writer
	n int64
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.Writer.Write(p)
	c.n += int64(n)
	return n, err
}

type packedFrame struct{ at, size, rawAt, rawSize int64 }

// packTable reads where the frames of a packed file are. The original has raw bytes.
func packTable(ctx context.Context, b Backend, key string, raw int64) (frames []packedFrame, total int64, err error) {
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
	if length+8 > size || n > (raw+packLeast-1)/packLeast {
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

// openPacked reads a range of the original, which has raw bytes.
func openPacked(ctx context.Context, b Backend, key string, raw, offset, length int64) (io.ReadCloser, int64, error) {
	frames, total, err := packTable(ctx, b, key, raw)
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
	size := frames[last].at + frames[last].size - from
	rc, err := b.Open(ctx, key, from, size)
	if err != nil {
		return nil, 0, err
	}
	u := &unpacker{src: source{ReadCloser: rc, left: size}, dec: decoders.Get().(*zstd.Decoder), skip: offset - frames[first].rawAt, left: end - offset}
	if err := u.dec.Reset(&u.src); err != nil {
		_ = u.Close()
		return nil, 0, err
	}
	return u, total, nil
}

// unpacker opens frames only as far as somebody reads.
type unpacker struct {
	src        source
	dec        *zstd.Decoder
	skip, left int64
}

func (u *unpacker) Read(p []byte) (int, error) {
	if u.skip > 0 {
		n, err := io.CopyN(io.Discard, u.dec, u.skip)
		if u.skip -= n; err != nil {
			return 0, u.why()
		}
	}
	if u.left <= 0 {
		return 0, io.EOF
	}
	n, err := u.dec.Read(p[:min(int64(len(p)), u.left)])
	if u.left -= int64(n); err != nil && (err != io.EOF || u.left > 0) {
		return n, u.why()
	}
	return n, nil
}

// why tells a file that is damaged from one that did not come whole.
func (u *unpacker) why() error { return cmpErr(u.src.err, ErrDamaged) }

func (u *unpacker) Close() error {
	if u.dec != nil {
		_ = u.dec.Reset(nil) // or it stays with this file
		decoders.Put(u.dec)
		u.dec = nil
	}
	return u.src.Close()
}

// source is the packed bytes of some frames. It remembers what went wrong with them.
type source struct {
	io.ReadCloser
	left int64
	err  error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if s.left -= int64(n); err == io.EOF && s.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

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
