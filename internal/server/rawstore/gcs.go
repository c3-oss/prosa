package rawstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// cloudBucket keeps files in Google Cloud Storage, over its JSON API. The
// official client adds 25 MB to the binary for these six requests.
type cloudBucket struct {
	client                *http.Client
	end                   string
	name, prefix, project string
	variable              string
}

const gcsScope = "https://www.googleapis.com/auth/devstorage.read_write"

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func newGCS(endpoint, name, prefix, project, secret, variable string) (Backend, error) {
	b := &cloudBucket{client: webClient, end: strings.TrimSuffix(endpoint, "/"), name: name, prefix: prefix, project: project, variable: variable}
	if endpoint != "" && secret == "" {
		return b, nil // an emulator
	}
	if endpoint == "" {
		b.end = "https://storage.googleapis.com"
	}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, webClient)
	var creds *google.Credentials
	var err error
	if secret != "" {
		var file struct {
			Type      string `json:"type"`
			ProjectID string `json:"project_id"`
		}
		if json.Unmarshal([]byte(secret), &file) != nil || file.Type == "" {
			return nil, fmt.Errorf("%s_SECRET is not a Google key. Use %s_SECRET_FILE with the path of the JSON file of a service account", variable, variable)
		}
		creds, err = google.CredentialsFromJSONWithType(ctx, []byte(secret), google.CredentialsType(file.Type), gcsScope)
	} else {
		creds, err = google.FindDefaultCredentials(ctx, gcsScope)
	}
	if err != nil {
		return nil, fmt.Errorf("there are no Google credentials for gs://%s. Set %s_SECRET_FILE to the JSON file of a service account", name, variable)
	}
	if project == "" {
		b.project = creds.ProjectID
	}
	b.client = &http.Client{Transport: &oauth2.Transport{Source: creds.TokenSource, Base: webClient.Transport}}
	return b, nil
}

func (b *cloudBucket) object(key string) string {
	return b.end + "/storage/v1/b/" + url.PathEscape(b.name) + "/o/" + url.PathEscape(b.prefix+key)
}

// ask sends a request and turns an answer that is no success into an error.
func (b *cloudBucket) ask(ctx context.Context, method, address string, body io.ReadSeeker, change func(*http.Request)) (*http.Response, error) {
	resp, err := send(ctx, b.client, body, func(ctx context.Context, r io.Reader) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, method, address, r)
		if err == nil && change != nil {
			change(req)
		}
		return req, err
	})
	if err != nil {
		var token *oauth2.RetrieveError
		if errors.As(err, &token) {
			return nil, &Problem{Kind: Expired, Say: "Google does not accept the key of the service account.", Fix: "It may have expired or been deleted. Make a new one and restart the server.", Err: err}
		}
		return nil, explainNet(strings.TrimPrefix(strings.TrimPrefix(b.end, "https://"), "http://"), err)
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return nil, b.explain(resp.StatusCode, string(said))
}

func (b *cloudBucket) Prepare(ctx context.Context, create bool) error {
	resp, err := b.ask(ctx, http.MethodGet, b.end+"/storage/v1/b/"+url.PathEscape(b.name)+"/o?maxResults=1", nil, nil)
	if err == nil {
		return resp.Body.Close()
	}
	if errors.Is(err, ErrNotFound) {
		err = b.gone(err)
	}
	if p := AsProblem(err); p.Kind == Denied {
		return nil // it may lack the right to list and still read and write
	} else if p.Kind != Gone || !create || b.project == "" {
		return err
	}
	body, _ := json.Marshal(map[string]string{"name": b.name})
	resp, err = b.ask(ctx, http.MethodPost, b.end+"/storage/v1/b?project="+url.QueryEscape(b.project), strings.NewReader(string(body)), func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
	})
	if err != nil {
		return &Problem{Kind: Gone, Say: "There is no bucket " + b.name + ", and this account may not create it.", Fix: "Create the bucket, or check its name.", Err: err}
	}
	return resp.Body.Close()
}

func (b *cloudBucket) gone(err error) error {
	return &Problem{Kind: Gone, Say: "There is no bucket " + b.name + " in Google Cloud Storage.", Fix: "Create it, or check its name.", Err: err}
}

func (b *cloudBucket) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	return b.upload(ctx, "uploadType=media&name="+url.QueryEscape(b.prefix+key), "application/octet-stream", body, size)
}

func (b *cloudBucket) Create(ctx context.Context, key string, body []byte) error {
	name, _ := json.Marshal(map[string]string{"name": b.prefix + key})
	const edge = "prosa-part"
	all := "--" + edge + "\r\nContent-Type: application/json\r\n\r\n" + string(name) +
		"\r\n--" + edge + "\r\nContent-Type: application/octet-stream\r\n\r\n" + string(body) + "\r\n--" + edge + "--\r\n"
	return b.upload(ctx, "uploadType=multipart&ifGenerationMatch=0", "multipart/related; boundary="+edge, strings.NewReader(all), int64(len(all)))
}

func (b *cloudBucket) upload(ctx context.Context, query, kind string, body io.ReadSeeker, size int64) error {
	address := b.end + "/upload/storage/v1/b/" + url.PathEscape(b.name) + "/o?" + query
	resp, err := b.ask(ctx, http.MethodPost, address, whole{body, size}, func(r *http.Request) {
		r.ContentLength = size
		r.Header.Set("Content-Type", kind)
	})
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (b *cloudBucket) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if length == 0 {
		return http.NoBody, nil
	}
	resp, err := b.ask(ctx, http.MethodGet, b.object(key)+"?alt=media", nil, func(r *http.Request) { rangeHeader(r, offset, length) })
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (b *cloudBucket) Size(ctx context.Context, key string) (int64, error) {
	resp, err := b.ask(ctx, http.MethodGet, b.object(key)+"?fields=size", nil, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	var o struct {
		Size int64 `json:"size,string"`
	}
	o.Size = -1 // it may be left out
	if err := json.NewDecoder(resp.Body).Decode(&o); err != nil {
		return 0, fmt.Errorf("read the size of %s: %w", key, err)
	}
	return o.Size, nil
}

func (b *cloudBucket) List(ctx context.Context, prefix string, tell func(string, int64)) error {
	query := url.Values{"prefix": {b.prefix + prefix}, "fields": {"items(name,size),nextPageToken"}}
	for {
		resp, err := b.ask(ctx, http.MethodGet, b.end+"/storage/v1/b/"+url.PathEscape(b.name)+"/o?"+query.Encode(), nil, nil)
		if err != nil {
			return err
		}
		var page struct {
			Items []struct {
				Name string `json:"name"`
				Size int64  `json:"size,string"`
			} `json:"items"`
			Next string `json:"nextPageToken"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		_ = resp.Body.Close()
		if err != nil {
			return fmt.Errorf("read the list of files: %w", err)
		}
		for _, o := range page.Items {
			tell(strings.TrimPrefix(o.Name, b.prefix), o.Size)
		}
		if page.Next == "" {
			return nil
		}
		query.Set("pageToken", page.Next)
	}
}

func (b *cloudBucket) Remove(ctx context.Context, key string) error {
	resp, err := b.ask(ctx, http.MethodDelete, b.object(key), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (b *cloudBucket) Close() error { return nil }

func (b *cloudBucket) explain(status int, said string) error {
	err := fmt.Errorf("status %d: %s", status, strings.Join(strings.Fields(said), " "))
	switch {
	case status == http.StatusNotFound && strings.Contains(said, "bucket does not exist"):
		return b.gone(err)
	case status == http.StatusNotFound:
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	case status == http.StatusUnauthorized:
		return &Problem{Kind: Denied, Say: "Google does not accept the credentials.", Fix: "Check " + b.variable + "_SECRET_FILE.", Err: err}
	case status == http.StatusForbidden:
		return &Problem{Kind: Denied, Say: "This account may not use the bucket " + b.name + ".", Fix: "Give it the role Storage Object Admin on the bucket.", Err: err}
	case status == http.StatusTooManyRequests, status >= 500:
		return &Problem{Kind: Unreachable, Say: "Google Cloud Storage cannot answer now.", Fix: "It usually recovers by itself.", Err: err}
	}
	return err
}

// whole is a body that has to have size bytes. A request whose body fails is
// cut off, and the cloud keeps nothing of it.
type whole struct {
	io.ReadSeeker
	size int64
}

func (w whole) Read(p []byte) (int, error) {
	n, err := w.ReadSeeker.Read(p)
	if err == io.EOF {
		if at, _ := w.Seek(0, io.SeekCurrent); at < w.size {
			return n, fmt.Errorf("%d bytes came instead of %d: %w", at, w.size, io.ErrUnexpectedEOF)
		}
	}
	return n, err
}
