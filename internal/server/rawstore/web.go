package rawstore

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
)

// webTries is how often a request that failed on the way is sent.
const webTries = 4

var webClient = &http.Client{Transport: &http.Transport{
	Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 16,
	IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second,
}}

// send makes a request anew for each try, because it carries a date and a body.
// Answers that a later try can change are tried again.
func send(ctx context.Context, client *http.Client, body io.ReadSeeker, make func(context.Context, io.Reader) (*http.Request, error)) (*http.Response, error) {
	for try := 1; ; try++ {
		var r io.Reader
		if body != nil {
			if _, err := body.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			r = io.NopCloser(body) // the transport would close it
		}
		req, err := make(ctx, r)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		again := err != nil || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500
		if !again || try == webTries || ctx.Err() != nil {
			return resp, withoutURL(err)
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		wait := time.Duration(1<<try) * 100 * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait + rand.N(wait)):
		}
	}
}

// withoutURL leaves the address out of an error, because it can carry a token.
func withoutURL(err error) error {
	var full *url.Error
	if errors.As(err, &full) {
		return full.Err
	}
	return err
}

// rangeHeader asks for part of a file. A length below zero means the rest.
func rangeHeader(req *http.Request, offset, length int64) {
	switch {
	case length >= 0:
		req.Header.Set("Range", "bytes="+itoa(offset)+"-"+itoa(offset+length-1))
	case offset > 0:
		req.Header.Set("Range", "bytes="+itoa(offset)+"-")
	}
}
