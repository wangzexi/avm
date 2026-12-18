package guest

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// 6c6ffb4 的协议字节，已安装的 Agent 可能继续使用此协议。
const (
	historicalInput = `{"argv":["/bin/sh","-c","/bin/cat; printf bad \u003e\u00262; exit 3"]}` + "\n" +
		"i\x00\x00\x00\x03a\x00b" + "e\x00\x00\x00\x00"
	historicalStdout = "o\x00\x00\x00\x03a\x00b"
	historicalStderr = "r\x00\x00\x00\x03bad"
	historicalExit   = "x\x00\x00\x00\x04\x00\x00\x00\x03"
)

func TestGoSessionMatchesHistoricalProtocol(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	deadline := time.Now().Add(5 * time.Second)
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	checked := make(chan error, 1)
	go func() {
		defer peer.Close()
		got := make([]byte, len(historicalInput))
		if _, err := io.ReadFull(peer, got); err != nil {
			checked <- err
			return
		}
		if string(got) != historicalInput {
			checked <- fmt.Errorf("request frames: got %q, want %q", got, historicalInput)
			return
		}
		_, err := io.WriteString(peer, historicalStdout+historicalStderr+historicalExit)
		checked <- err
	}()
	var stdout, stderr bytes.Buffer
	status, err := Run(client, sh("/bin/cat; printf bad >&2; exit 3"), strings.NewReader("a\x00b"), &stdout, &stderr)
	if checkErr := <-checked; checkErr != nil {
		t.Error(checkErr)
	}
	if err != nil || status != 3 || stdout.String() != "a\x00b" || stderr.String() != "bad" {
		t.Fatalf("status %d, stdout %q, stderr %q, error %v", status, &stdout, &stderr, err)
	}
}

func TestSwiftAgentMatchesHistoricalProtocol(t *testing.T) {
	conn, err := agent(t)()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// 刚编译出的 Agent 首次启动会被系统扫描，冷启动要等几秒。
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, historicalInput); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	// stdout 和 stderr 来自独立管道，只有退出帧必须排在最后。
	if err != nil || (string(got) != historicalStdout+historicalStderr+historicalExit &&
		string(got) != historicalStderr+historicalStdout+historicalExit) {
		t.Fatalf("response frames: %q, error %v", got, err)
	}
}
