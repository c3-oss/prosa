package rawstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// container keeps files in Azure Blob Storage, over its REST API: six
// requests, signed as "Authorize with Shared Key" in the Azure docs says.
type container struct {
	end           *url.URL // up to the account
	account, name string
	prefix        string
	key           []byte
	sas           string
	variable      string
}

const azureVersion = "2023-11-03"

func newAzure(endpoint, account, name, prefix, secret, variable string) (Backend, error) {
	c := &container{account: account, name: name, prefix: prefix, variable: variable}
	if endpoint == "" {
		endpoint = "https://" + account + ".blob.core.windows.net"
	}
	var err error
	if c.end, err = url.Parse(strings.TrimSuffix(endpoint, "/")); err != nil {
		return nil, err
	}
	if sas := strings.TrimPrefix(secret, "?"); strings.Contains(sas, "sig=") {
		c.sas = sas
		return c, nil
	}
	if c.key, err = base64.StdEncoding.DecodeString(secret); err != nil {
		return nil, fmt.Errorf("%s_SECRET is neither an access key of the storage account nor a SAS token", variable)
	}
	return c, nil
}

func (c *container) ask(ctx context.Context, method, key, query string, body io.ReadSeeker, change func(*http.Request)) (*http.Response, error) {
	resp, err := send(ctx, webClient, body, func(ctx context.Context, r io.Reader) (*http.Request, error) {
		u := *c.end
		u.Path += "/" + c.name
		if key != "" {
			u.Path += "/" + c.prefix + key
		}
		u.RawQuery = query
		if c.sas != "" {
			u.RawQuery = strings.Trim(query+"&"+c.sas, "&")
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), r)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-ms-version", azureVersion)
		req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
		if change != nil {
			change(req)
		}
		if c.key != nil {
			c.sign(req)
		}
		return req, nil
	})
	if err != nil {
		return nil, explainNet(c.end.Host, err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return nil, c.explain(resp.StatusCode, resp.Header.Get("x-ms-error-code"), string(said))
}

func (c *container) sign(r *http.Request) {
	length := ""
	if r.ContentLength > 0 {
		length = itoa(r.ContentLength)
	}
	h := r.Header.Get
	lines := []string{r.Method, "", "", length, "", h("Content-Type"), "", "", "", h("If-None-Match"), "", h("Range")}
	var own []string
	for name := range r.Header {
		if name = strings.ToLower(name); strings.HasPrefix(name, "x-ms-") {
			own = append(own, name+":"+h(name))
		}
	}
	slices.Sort(own)
	lines = append(append(lines, own...), "/"+c.account+r.URL.EscapedPath())
	query := r.URL.Query()
	names := make([]string, 0, len(query))
	for name := range query {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		lines = append(lines, strings.ToLower(name)+":"+strings.Join(query[name], ","))
	}
	mac := hmac.New(sha256.New, c.key)
	_, _ = io.WriteString(mac, strings.Join(lines, "\n"))
	r.Header.Set("Authorization", "SharedKey "+c.account+":"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func (c *container) Prepare(ctx context.Context, create bool) error {
	resp, err := c.ask(ctx, http.MethodGet, "", "restype=container", nil, nil)
	if err == nil {
		return resp.Body.Close()
	}
	if errors.Is(err, ErrNotFound) || AsProblem(err).Kind == Gone {
		err = c.gone(err)
		if !create {
			return err
		}
		resp, made := c.ask(ctx, http.MethodPut, "", "restype=container", nil, nil)
		if made != nil {
			return err
		}
		return resp.Body.Close()
	}
	if c.sas != "" && AsProblem(err).Kind == Denied {
		return nil // a token for files says nothing about the container
	}
	return err
}

func (c *container) gone(err error) error {
	return &Problem{Kind: Gone, Say: "There is no container " + c.name + " in the storage account " + c.account + ".", Fix: "Create it, or check its name.", Err: err}
}

func (c *container) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return c.put(ctx, key, body, size, "")
}

func (c *container) Create(ctx context.Context, key string, body []byte) error {
	return c.put(ctx, key, bytes.NewReader(body), int64(len(body)), "*")
}

func (c *container) put(ctx context.Context, key string, body io.ReadSeeker, size int64, except string) error {
	resp, err := c.ask(ctx, http.MethodPut, key, "", whole{body, size}, func(r *http.Request) {
		r.ContentLength = size
		if size == 0 {
			r.Body = http.NoBody
		}
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("x-ms-blob-type", "BlockBlob")
		if except != "" {
			r.Header.Set("If-None-Match", except)
		}
	})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (c *container) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if length == 0 {
		return http.NoBody, nil
	}
	resp, err := c.ask(ctx, http.MethodGet, key, "", nil, func(r *http.Request) { rangeHeader(r, offset, length) })
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *container) Size(ctx context.Context, key string) (int64, error) {
	resp, err := c.ask(ctx, http.MethodHead, key, "", nil, nil)
	if err != nil {
		return 0, err
	}
	return resp.ContentLength, resp.Body.Close()
}

func (c *container) List(ctx context.Context, prefix string, tell func(string, int64)) error {
	query := url.Values{"restype": {"container"}, "comp": {"list"}, "prefix": {c.prefix + prefix}, "maxresults": {strconv.Itoa(listPage)}}
	for {
		resp, err := c.ask(ctx, http.MethodGet, "", strings.ReplaceAll(query.Encode(), "+", "%20"), nil, nil)
		if err != nil {
			return err
		}
		var page struct {
			Blobs []struct {
				Name struct {
					Text    string `xml:",chardata"`
					Encoded bool   `xml:"Encoded,attr"` // it has signs that XML cannot carry
				}
				Size int64 `xml:"Properties>Content-Length"`
			} `xml:"Blobs>Blob"`
			Next string `xml:"NextMarker"`
		}
		err = xml.NewDecoder(resp.Body).Decode(&page)
		_ = resp.Body.Close()
		if err != nil {
			return fmt.Errorf("read the list of files: %w", err)
		}
		for _, o := range page.Blobs {
			name := o.Name.Text
			if o.Name.Encoded {
				if name, err = url.PathUnescape(name); err != nil {
					return fmt.Errorf("read the list of files: %w", err)
				}
			}
			tell(strings.TrimPrefix(name, c.prefix), o.Size)
		}
		if page.Next == "" {
			return nil
		}
		query.Set("marker", page.Next)
	}
}

func (c *container) Remove(ctx context.Context, key string) error {
	resp, err := c.ask(ctx, http.MethodDelete, key, "", nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (c *container) Close() error { return nil }

func (c *container) explain(status int, code, said string) error {
	// Only the first line of the message: the rest can repeat what was signed.
	_, message, _ := strings.Cut(said, "<Message>")
	message, _, _ = strings.Cut(message, "<")
	message, _, _ = strings.Cut(message, "\n")
	err := fmt.Errorf("status %d %s: %s", status, code, strings.TrimSpace(message))
	switch {
	case code == "ContainerNotFound", code == "ContainerBeingDeleted":
		return c.gone(err)
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case status == http.StatusForbidden && c.sas != "" && strings.Contains(said, "xpir"), code == "AuthenticationFailed" && c.sas != "" && c.expired():
		return &Problem{Kind: Expired, Say: "The SAS token for " + c.account + " has expired.", Fix: "Make a new one, put it in " + c.variable + "_SECRET and restart the server.", Err: err}
	case code == "AuthorizationPermissionMismatch", code == "InsufficientAccountPermissions":
		return &Problem{Kind: Denied, Say: "This token may not use the container " + c.name + ".", Fix: "Let it read, write and delete.", Err: err}
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return &Problem{Kind: Denied, Say: "Azure does not accept the key of " + c.account + ".", Fix: "Check " + c.variable + "_SECRET.", Err: err}
	case status == http.StatusTooManyRequests, status >= 500:
		return &Problem{Kind: Unreachable, Say: "Azure cannot answer now.", Fix: "It usually recovers by itself.", Err: err}
	}
	return err
}

// expired reads the end date that a SAS token carries.
func (c *container) expired() bool {
	q, _ := url.ParseQuery(c.sas)
	for _, form := range []string{time.RFC3339, "2006-01-02T15:04Z", time.DateOnly} {
		if end, err := time.Parse(form, q.Get("se")); err == nil {
			return time.Now().After(end)
		}
	}
	return false
}
