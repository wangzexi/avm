package guest

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestExecSendsArgvAndReturnsStatus(t *testing.T) {
	root, err := os.MkdirTemp(".", ".avm-exec-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	path := filepath.Join(root, "exec.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	received := make(chan []string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var argv []string
		if err := json.NewDecoder(conn).Decode(&argv); err != nil {
			return
		}
		received <- argv
		_ = json.NewEncoder(conn).Encode(Reply{Status: 7, Output: []byte("guest output")})
	}()
	argv := []string{"/bin/sh", "-c", "exit 7"}
	reply, err := Exec(root, 2*time.Second, argv...)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Status != 7 || string(reply.Output) != "guest output" || !reflect.DeepEqual(<-received, argv) {
		t.Fatalf("unexpected reply: %+v", reply)
	}
}
