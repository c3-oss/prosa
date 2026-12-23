// Package boardmcp is the way of an agent to the board of its card: a small MCP
// server that talks over its input and output. The agent starts it, and the
// runner decides which board it opens.
package boardmcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"time"

	"connectrpc.com/connect"

	"github.com/c3-oss/prosa/gen/go/prosa/v1/prosav1connect"
	"github.com/c3-oss/prosa/internal/buildinfo"
)

// CredEnv names the file with the Cred. An argument or the environment of the
// agent would show the key to more programs.
const CredEnv = "PROSA_BOARD_CRED"

// Cred is what opens a board, for as long as one message lasts.
type Cred struct {
	Server string `json:"server"`
	Key    string `json:"key"`
}

// ReadCred reads the file that CredEnv names.
func ReadCred() (Cred, error) {
	var c Cred
	path := os.Getenv(CredEnv)
	if path == "" {
		return c, errors.New("prosa starts this for an agent that works on a card. To use a board yourself, see: prosa cards --help")
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return c, errors.New("this turn is over, so the board is closed to it")
	}
	if json.Unmarshal(body, &c) != nil || c.Server == "" || c.Key == "" {
		return c, errors.New("the file with the way to the board cannot be read")
	}
	return c, nil
}

// Client talks to the server as the agent of a run.
func Client(c Cred) prosav1connect.BoardsServiceClient {
	return prosav1connect.NewBoardsServiceClient(&http.Client{Timeout: 40 * time.Second}, c.Server, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
				req.Header().Set("Authorization", "Run "+c.Key)
				return next(ctx, req)
			}
		},
	)))
}

// versions of the protocol that this speaks, the newest first.
var versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const (
	parseError     = -32700
	invalidRequest = -32600
	unknownMethod  = -32601
	invalidParams  = -32602
)

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *problem        `json:"error,omitempty"`
}

type problem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *problem) Error() string { return p.Message }

type server struct {
	boards prosav1connect.BoardsServiceClient
	once   string // tells the requests of this process apart from another one's
}

// Serve answers the lines of in until it ends. One call comes after the other,
// so that a comment is there before the question about it.
func Serve(ctx context.Context, client prosav1connect.BoardsServiceClient, in io.Reader, out io.Writer) error {
	s := &server{boards: client, once: rand.Text()}
	lines, enc := bufio.NewReader(in), json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for {
		line, err := lines.ReadBytes('\n')
		if reply := s.answer(ctx, line); reply != nil {
			if err := enc.Encode(reply); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *server) answer(ctx context.Context, line []byte) *message {
	if len(slices.DeleteFunc(slices.Clone(line), func(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' })) == 0 {
		return nil
	}
	fail := func(id json.RawMessage, code int, text string) *message {
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		return &message{Version: "2.0", ID: id, Error: &problem{code, text}}
	}
	var m message
	if !json.Valid(line) {
		return fail(nil, parseError, "this is not JSON")
	}
	if json.Unmarshal(line, &m) != nil || m.Version != "2.0" {
		return fail(nil, invalidRequest, "this is not a JSON-RPC request")
	}
	if len(m.ID) == 0 || m.Method == "" { // a notification, or an answer to nothing that was asked
		return nil
	}
	result, err := s.handle(ctx, m)
	var known *problem
	if errors.As(err, &known) {
		return fail(m.ID, known.Code, known.Message)
	}
	return &message{Version: "2.0", ID: m.ID, Result: result}
}

func (s *server) handle(ctx context.Context, m message) (any, error) {
	switch m.Method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if !slices.Contains(versions, p.Version) {
			p.Version = versions[0]
		}
		return map[string]any{
			"protocolVersion": p.Version, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "prosa-board", "version": buildinfo.Version},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return nil, &problem{invalidParams, "a call has a name and arguments"}
		}
		at := slices.IndexFunc(tools, func(t tool) bool { return t.Name == p.Name })
		if at < 0 {
			return nil, &problem{invalidParams, fmt.Sprintf("there is no tool called %q", p.Name)}
		}
		text, err := tools[at].call(ctx, s, p.Arguments, s.once+"-"+string(m.ID))
		if err != nil {
			text = said(err)
		}
		return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": err != nil}, nil
	}
	return nil, &problem{unknownMethod, "there is no method " + m.Method}
}

// said is an error in words that an agent can act on.
func said(err error) string {
	var known *connect.Error
	if !errors.As(err, &known) {
		return sentence(err.Error())
	}
	switch known.Code() {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeInternal, connect.CodeUnknown:
		return "The board does not answer right now. Go on with your work, and try again later."
	}
	return sentence(known.Message())
}
