package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

type siteResult struct {
	// Code is 0 when nothing answered.
	Code    int     `json:"code"`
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
	client := &http.Client{
		Timeout: measureTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(_ context.Context, _, named string) (net.Conn, error) {
				if address != "" {
					named = address
				}
				ours, theirs := net.Pipe()
				go exit.route(context.WithoutCancel(ctx), theirs, "10.77.0.2:50000", named)
				return ours, nil
			},
		},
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
	return siteResult{Code: response.StatusCode, Seconds: time.Since(started).Seconds(), Body: string(body)}
}
