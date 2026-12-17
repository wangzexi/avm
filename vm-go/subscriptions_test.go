//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"local.avm/vm/internal/plan"
)

func TestSubscriptionsAreRefreshedOnceADayAndKeepTheirNames(t *testing.T) {
	list := "trojan://pw@127.0.0.1:443#HK"
	var asked atomic.Int32
	server := localSubscriptionServer(t, func(out http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = io.WriteString(out, list)
	})
	root := t.TempDir()
	config := filepath.Join(root, "singbox.json")
	listen(func(map[string]any) {})
	defer listen(nil)

	window := &routingWindow{root: root, gateway: "/usr/bin/true", config: config}
	var err error
	if window.hash, err = savedHash(config); err != nil {
		t.Fatal(err)
	}
	if err := window.change(func() {
		window.body.Merge(server.URL, []plan.Node{{Name: "old", Kind: "trojan", Dial: map[string]any{"type": "trojan"}}})
		window.body.Rename(plan.SourceID(server.URL), "  家里的 ")
	}); err != nil {
		t.Fatal(err)
	}

	daily := &routingWindow{root: root, gateway: "/usr/bin/true", config: config}
	for range 2 {
		if err := daily.refreshSubscriptions(context.Background(), subscriptionsEvery, nil); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := plan.Load(config)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 || len(saved.Nodes) != 1 || saved.Nodes[0].Name != "HK" {
		t.Fatalf("asked %d times, nodes %+v", asked.Load(), saved.Nodes)
	}
	if listed := saved.Listed(); len(listed) != 1 || listed[0].Name != "家里的" {
		t.Fatalf("%+v", listed)
	}

	// The window read the file before the refresh; renaming must not undo it.
	window.subscribe(`{"rename":true,"id":"` + plan.SourceID(server.URL) + `","name":""}`)
	saved, _ = plan.Load(config)
	if saved.Nodes[0].Name != "HK" || saved.Listed()[0].Name == "家里的" {
		t.Fatalf("%+v %+v", saved.Nodes, saved.Listed())
	}
	if _, err := os.Stat(filepath.Join(root, subscriptionsStamp)); err != nil {
		t.Fatal(err)
	}
}

func localSubscriptionServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("沙箱无法绑定回环端口：%v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func windowSubscriptionLink(t *testing.T, loopback bool, handler http.HandlerFunc) string {
	t.Helper()
	if loopback {
		return localSubscriptionServer(t, handler).URL
	}
	useSubscriptionTransport(t, func(r *http.Request) (*http.Response, error) {
		out := httptest.NewRecorder()
		handler(out, r)
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return out.Result(), nil
	})
	return "http://127.0.0.1/subscription"
}

func subscriptionWindow(t *testing.T, link string) *routingWindow {
	t.Helper()
	root := t.TempDir()
	w := &routingWindow{root: root, config: filepath.Join(root, "singbox.json"), gateway: filepath.Join(root, "gateway")}
	script := `#!/bin/sh
[ "$1" = check ] && exit 0
if grep -q '"server_port":[[:space:]]*2222' "$2"; then country=JP
elif grep -q '"server_port":[[:space:]]*1111' "$2"; then country=HK
else exit 1
fi
printf '[{"code":200,"seconds":0.02,"body":"loc=%s\\n"}]' "$country"
`
	if err := os.WriteFile(w.gateway, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	w.body = plan.Plan{Nodes: []plan.Node{{ID: "old", Name: "旧节点", Kind: "trojan", Dial: map[string]any{
		"type": "trojan", "server": "127.0.0.1", "server_port": 1111,
	}}}}
	if link != "" {
		w.body.Subscriptions = []string{link}
		w.body.Nodes[0].Source = plan.SourceID(link)
	}
	var err error
	if w.hash, err = savedHash(w.config); err != nil {
		t.Fatal(err)
	}
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	listen(func(map[string]any) {})
	t.Cleanup(func() { listen(nil) })
	t.Cleanup(w.processes.stop)
	return w
}

func TestWindowRefreshMergesBeforeMeasuringAndThrottlesReopen(t *testing.T) {
	for _, transport := range []string{"替身传输", "回环 HTTP"} {
		t.Run(transport, func(t *testing.T) {
			var asked atomic.Int32
			link := windowSubscriptionLink(t, transport == "回环 HTTP", func(out http.ResponseWriter, _ *http.Request) {
				asked.Add(1)
				_, _ = io.WriteString(out, "trojan://fake@127.0.0.1:2222#新节点")
			})
			checkWindowRefresh(t, link, &asked)
		})
	}
}

func checkWindowRefresh(t *testing.T, link string, asked *atomic.Int32) {
	t.Helper()
	w := subscriptionWindow(t, link)
	stamp := filepath.Join(w.root, subscriptionsStamp)
	if err := replaceFile(stamp, nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-20 * time.Minute)
	if err := os.Chtimes(stamp, old, old); err != nil {
		t.Fatal(err)
	}
	var published []plan.Node
	listen(func(payload map[string]any) {
		if nodes, ok := payload["nodes"].([]plan.Node); ok && payload["message"] == "" {
			published = nodes
		}
	})
	w.refreshAndMeasure(context.Background(), io.Discard)
	if asked.Load() != 1 || len(published) != 2 || published[1].Name != "新节点" || w.exits[published[1].ID] != "JP" {
		t.Fatalf("节点没有在刷新后发布和测速，请求数 %d，节点 %v，出口 %v", asked.Load(), published, w.exits)
	}
	info, err := os.Stat(stamp)
	if err != nil || !info.ModTime().After(old) {
		t.Fatalf("没有更新每日刷新时间：%v，%v", info, err)
	}
	w.delays = nil
	w.refreshAndMeasure(context.Background(), io.Discard)
	if asked.Load() != 1 || w.delays[published[1].ID] != 20 {
		t.Errorf("同一进程再次打开应只测速，请求数 %d，耗时 %v", asked.Load(), w.delays)
	}
	reopened := &routingWindow{root: w.root, config: w.config, gateway: w.gateway}
	reopened.refreshAndMeasure(context.Background(), io.Discard)
	if asked.Load() != 1 || reopened.delays[published[1].ID] != 20 {
		t.Errorf("重开窗口应只测速，请求数 %d，耗时 %v", asked.Load(), reopened.delays)
	}
	if err := reopened.refreshSubscriptions(context.Background(), subscriptionsEvery, nil); err != nil || asked.Load() != 1 {
		t.Errorf("每日刷新应从窗口刷新成功后顺延，请求数 %d，错误 %v", asked.Load(), err)
	}
}

func TestWindowRefreshWithoutSubscriptionStillMeasures(t *testing.T) {
	w := subscriptionWindow(t, "")
	var called bool
	useSubscriptionTransport(t, func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("意外请求")
	})
	w.refreshAndMeasure(context.Background(), io.Discard)
	if called || w.exits["old"] != "HK" {
		t.Fatalf("无订阅时应只测速，请求 %t，出口 %v", called, w.exits)
	}
}

func TestWindowRefreshFailureStillMeasuresWithoutExposingLink(t *testing.T) {
	const link = "http://127.0.0.1/private-token?secret=fake"
	w := subscriptionWindow(t, link)
	useSubscriptionTransport(t, func(r *http.Request) (*http.Response, error) {
		return nil, errors.New(r.URL.String())
	})
	listen(func(payload map[string]any) {
		if message, ok := payload["message"].(string); ok && message != "" {
			t.Errorf("后台失败发到了页面：%s", message)
		}
	})
	var log bytes.Buffer
	w.refreshAndMeasure(context.Background(), &log)
	if w.exits["old"] != "HK" || !strings.Contains(log.String(), "连不上 127.0.0.1") || strings.Contains(log.String(), "private-token") || strings.Contains(log.String(), "secret=fake") {
		t.Fatalf("失败后测速或日志不符合预期，出口 %v，日志 %q", w.exits, log.String())
	}
	if _, err := os.Stat(filepath.Join(w.root, subscriptionsStamp)); !os.IsNotExist(err) {
		t.Fatalf("失败后记录了刷新成功：%v", err)
	}
}

func TestWindowCloseCancelsSubscriptionRefresh(t *testing.T) {
	for _, transport := range []string{"替身传输", "回环 HTTP"} {
		t.Run(transport, func(t *testing.T) {
			started, canceled := make(chan struct{}), make(chan struct{})
			link := windowSubscriptionLink(t, transport == "回环 HTTP", func(out http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/first") {
					_, _ = io.WriteString(out, "trojan://fake@127.0.0.1:2222#先下载完的节点")
					return
				}
				close(started)
				<-r.Context().Done()
				close(canceled)
			})
			checkWindowCloseCancelsRefresh(t, link, started, canceled)
		})
	}
}

func checkWindowCloseCancelsRefresh(t *testing.T, link string, started, canceled <-chan struct{}) {
	t.Helper()
	w := subscriptionWindow(t, link)
	w.body.Subscriptions = []string{link + "/first", link}
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	if err := w.handle(actionReady, ""); err != nil {
		t.Fatal(err)
	}
	wait := func(done <-chan struct{}, message string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(message)
		}
	}
	wait(started, "窗口打开后没有开始下载")
	done := make(chan struct{})
	go func() {
		w.processes.stop()
		close(done)
	}()
	wait(canceled, "窗口关闭后请求未取消")
	wait(done, "窗口关闭后刷新未退出")
	if len(w.exits) != 0 {
		t.Fatalf("窗口关闭后仍然测速：%v", w.exits)
	}
	saved, err := plan.Load(w.config)
	if err != nil || len(saved.Nodes) != 1 || saved.Nodes[0].ID != "old" {
		t.Fatalf("窗口关闭后合并了已下载的节点：%v，%v", saved.Nodes, err)
	}
}

func TestWindowRefreshKeepsLateDraftReferences(t *testing.T) {
	w := subscriptionWindow(t, "http://127.0.0.1/subscription")
	useSubscriptionTransport(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("trojan://fake@127.0.0.1:2222#新节点"))}, nil
	})
	w.refreshAndMeasure(context.Background(), io.Discard)
	if len(w.body.Nodes) != 1 || w.body.Nodes[0].ID == "old" {
		t.Fatalf("刷新后节点库仍有已移除节点：%v", w.body.Nodes)
	}
	if err := w.handle(25, `{"rules":{"other":{"stages":[["old"]]}}}`); err != nil {
		t.Fatal(err)
	}
	saved, err := plan.Load(w.config)
	if err != nil || len(saved.Nodes) != 2 || saved.Nodes[1].ID != "old" || !saved.Nodes[1].Missing {
		t.Fatalf("迟到的草稿引用没有保留已移除的节点：%v，%v", saved.Nodes, err)
	}
	if rule := saved.Rules["other"]; len(rule.Stages) != 1 || len(rule.Stages[0]) != 1 || rule.Stages[0][0] != "old" {
		t.Fatalf("刷新改动了草稿线路：%v", rule)
	}
}

func TestWindowRefreshMergesPartialResultsAroundRouteSave(t *testing.T) {
	const link = "http://127.0.0.1/ok"
	w := subscriptionWindow(t, link)
	w.body.Subscriptions = append(w.body.Subscriptions, "http://127.0.0.1/failed")
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	other := &routingWindow{root: w.root, config: w.config, gateway: w.gateway}
	useSubscriptionTransport(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/failed" {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
		}
		if err := other.handle(25, `{"rules":{"other":{"stages":[["old"]]}}}`); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("trojan://fake@127.0.0.1:2222#新节点"))}, nil
	})
	var log bytes.Buffer
	w.refreshAndMeasure(context.Background(), &log)
	saved, err := plan.Load(w.config)
	if err != nil || len(saved.Nodes) != 2 || saved.Nodes[0].ID != "old" || !saved.Nodes[0].Missing || w.exits[saved.Nodes[1].ID] != "JP" {
		t.Fatalf("部分成功后没有保留线路引用并测速新节点：%v，%v，%v", saved.Nodes, w.exits, err)
	}
	if rule := saved.Rules["other"]; len(rule.Stages) != 1 || len(rule.Stages[0]) != 1 || rule.Stages[0][0] != "old" {
		t.Fatalf("刷新覆盖了下载期间保存的线路：%v", rule)
	}
	if _, err := os.Stat(filepath.Join(w.root, subscriptionsStamp)); !os.IsNotExist(err) || !strings.Contains(log.String(), "503") {
		t.Fatalf("部分成功后应该只记录失败日志：%v，%q", err, log.String())
	}
}

func TestWindowRefreshDoesNotOverwriteAnotherSubscriptionUpdate(t *testing.T) {
	const link = "http://127.0.0.1/subscription"
	w := subscriptionWindow(t, link)
	other := &routingWindow{root: w.root, config: w.config, gateway: w.gateway}
	useSubscriptionTransport(t, func(r *http.Request) (*http.Response, error) {
		nodes, _ := plan.ParseSubscription(r.Context(), "trojan://fake@127.0.0.1:2222#较新的节点", plan.Resolve)
		if err := other.change(func() { other.merge([]fetchedNodes{{link, nodes}}, nil, false) }); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("trojan://fake@127.0.0.1:1111#晚到的节点"))}, nil
	})
	w.refreshAndMeasure(context.Background(), io.Discard)
	if len(w.body.Nodes) != 1 || w.body.Nodes[0].Name != "较新的节点" || w.exits[w.body.Nodes[0].ID] != "JP" {
		t.Fatalf("晚到的下载覆盖了已保存的更新：节点 %v，出口 %v", w.body.Nodes, w.exits)
	}
}

func TestRestoreDefaultReusesMatchingWindowMeasurements(t *testing.T) {
	w := subscriptionWindow(t, "")
	w.refreshAndMeasure(context.Background(), io.Discard)
	if err := os.WriteFile(w.gateway, []byte("#!/bin/sh\n[ \"$1\" = check ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := w.handle(25, `{"rules":{"other":{"stages":[["old"]]}}}`); err != nil {
		t.Fatal(err)
	}
	if message := w.restoreDefault(context.Background()); message != "线路已保存，等待网关加载" {
		t.Fatalf("没有沿用打开窗口时的测速：%q", message)
	}
	w.body.Nodes[0].Dial["server_port"] = 3333
	if err := w.commit(); err != nil {
		t.Fatal(err)
	}
	if message := w.restoreDefault(context.Background()); message != "节点都没连上，暂时没法恢复默认" {
		t.Fatalf("节点连接参数变更后不应沿用这轮测速：%q", message)
	}
}

func useSubscriptionTransport(t *testing.T, transport testRoundTrip) {
	t.Helper()
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	http.DefaultClient = &http.Client{Transport: transport}
}

func TestRefreshDoesNotRestoreDeletedSubscription(t *testing.T) {
	const link = "http://127.0.0.1:1"
	window := &routingWindow{}
	downloads := []fetchedNodes{{link, []plan.Node{{Name: "HK", Kind: "trojan"}}}}
	window.merge(downloads, nil, true)
	window.body.Unsubscribe(plan.SourceID(link), nil)
	if changes := window.merge(downloads, nil, false); changes != (plan.Changes{}) || len(window.body.Subscriptions) != 0 || len(window.body.Nodes) != 0 {
		t.Fatalf("refresh restored deleted subscription: %+v, %+v", changes, window.body)
	}
}

func TestSubscriptionMergeCountsDroppedNodes(t *testing.T) {
	window := &routingWindow{}
	window.body.Add(make([]plan.Node, 300))
	downloads := []fetchedNodes{
		{"http://127.0.0.1:1", []plan.Node{{Name: "HK"}}},
		{"http://127.0.0.1:2", []plan.Node{{Name: "JP"}}},
	}
	if changes := window.merge(downloads, nil, true); changes.Dropped != 2 {
		t.Fatalf("merge changes: %+v", changes)
	}
}

func TestPartialSubscriptionRefreshMergesWithoutStamping(t *testing.T) {
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	http.DefaultClient = &http.Client{Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/failed" {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("trojan://pw@127.0.0.1:443#HK")),
		}, nil
	})}
	root := t.TempDir()
	config := filepath.Join(root, "singbox.json")
	body := plan.Plan{Subscriptions: []string{"http://127.0.0.1/ok", "http://127.0.0.1/failed"}}
	data, err := body.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	window := &routingWindow{root: root, config: config, gateway: "/usr/bin/true"}
	if err := window.refreshSubscriptions(context.Background(), subscriptionsEvery, nil); err == nil {
		t.Fatal("refresh reported success despite a failed subscription")
	}
	if _, err := os.Stat(filepath.Join(root, subscriptionsStamp)); !os.IsNotExist(err) {
		t.Fatalf("partial refresh advanced the stamp: %v", err)
	}
	saved, err := plan.Load(config)
	if err != nil || len(saved.Nodes) != 1 || saved.Nodes[0].Name != "HK" {
		t.Fatalf("successful download was not saved: %+v, %v", saved, err)
	}
}
