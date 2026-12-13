package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

type siteResult struct {
	// Code is 0 when nothing answered.
	Code int `json:"code"`
	// Seconds is one round trip over an established connection.
	Seconds float64 `json:"seconds"`
	Body    string  `json:"body,omitempty"`
}

const measureTimeout = 8 * time.Second

// measureSites fetches each URL through the routes of a configuration that is
// not live, so a layout can be tried before it is applied. The requests are the
// host's own; the guest and the running gateway are not involved.
func measureSites(ctx context.Context, exit *SingExit, urls []string) []siteResult {
	results := make([]siteResult, len(urls))
	var group sync.WaitGroup
	for i, url := range urls {
		group.Add(1)
		go func() {
			defer group.Done()
			results[i] = measureThrough(ctx, exit, "", url)
		}()
	}
	group.Wait()
	return results
}

// measureThrough fetches url through the router, connecting to address when one
// is given instead of the host the URL names.
func measureThrough(ctx context.Context, exit *SingExit, address, url string) siteResult {
	transport := &http.Transport{
		DialContext: func(_ context.Context, _, named string) (net.Conn, error) {
			if address != "" {
				named = address
			}
			ours, theirs := net.Pipe()
			go exit.route(ctx, theirs, M.ParseSocksaddr("10.77.0.2:50000"), M.ParseSocksaddr(named))
			return ours, nil
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:       measureTimeout,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return siteResult{}
	}
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return siteResult{}
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<10))
	result := siteResult{Code: response.StatusCode, Seconds: time.Since(started).Seconds(), Body: string(body)}
	// The first visit also pays for resolving the name and setting up every hop,
	// several round trips nobody waits for again. A second one over the same
	// connection is the delay; a server that hangs up leaves the first figure.
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	response.Body.Close()
	// A page too long to read out costs the connection, so the next visit makes
	// a new one; only a visit that found it open counts.
	for range 2 {
		reused := false
		again := request.Clone(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) { reused = info.Reused },
		}))
		again.Method = http.MethodHead
		started = time.Now()
		second, err := client.Do(again)
		if err != nil {
			break
		}
		took := time.Since(started).Seconds()
		second.Body.Close()
		if reused {
			result.Seconds = took
			break
		}
	}
	return result
}
