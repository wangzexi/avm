//go:build darwin && arm64

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
)

//go:embed guest_avm.sh
var guestCommand string

// installScript puts the avm command in the guest, and gives it what it needs
// to reach the host or takes that away. It takes on/off, the address of the
// HTTP service (the screen), the token, the command itself and the address of
// the service that runs commands.
const installScript = `
umask 077
/bin/mkdir -p "$HOME/.config/avm" "$HOME/.local/bin" || exit 1
printf '%s\n' "$4" >"$HOME/.local/bin/avm.new" || exit 1
/bin/chmod 755 "$HOME/.local/bin/avm.new" && /bin/mv "$HOME/.local/bin/avm.new" "$HOME/.local/bin/avm" || exit 1
/usr/bin/grep -qs '# avm command' "$HOME/.zprofile" ||
	printf '\nexport PATH="$HOME/.local/bin:$PATH" # avm command\n' >>"$HOME/.zprofile" || exit 1
config="$HOME/.config/avm/host"
if [ "$1" = on ]; then
	printf '%s\n%s\n%s\n' "$2" "$3" "$5" >"$config"
else
	/bin/rm -f "$config"
fi`

// startHostControl lets the guest run commands on this Mac while the user has
// that switched on. The server is on loopback, which the guest reaches by the
// name "host"; the token keeps everything else on the Mac out.
func startHostControl(root string, done <-chan struct{}) func() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go: the guest cannot control the host:", err)
		return func() {}
	}
	commands, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		listener.Close()
		fmt.Fprintln(os.Stderr, "avm-vm-go: the guest cannot control the host:", err)
		return func() {}
	}
	token := rand.Text()
	server := &http.Server{Handler: hostControl(root, token), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	go serveHostExec(root, token, commands)
	address := "http://host:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port) + "/exec"
	commandAddress := "host:" + strconv.Itoa(commands.Addr().(*net.TCPAddr).Port)
	go installInGuest(root, address, token, commandAddress, done)
	return func() { _ = server.Close(); _ = commands.Close() }
}

// installInGuest installs the command and follows the switch. It repeats because the guest agent only
// answers after login.
func installInGuest(root, address, token, commandAddress string, done <-chan struct{}) {
	var applied string
	var last time.Time
	for {
		select {
		case <-done:
			return
		case <-time.After(3 * time.Second):
		}
		want := "off"
		if loadPreferences(root).GuestControl {
			want = "on"
		}
		if want == applied && time.Since(last) < time.Minute {
			continue
		}
		reply, err := guest.Exec(root, 30*time.Second, "/bin/sh", "-c", installScript, "avm",
			want, address, token, guestCommand, commandAddress)
		if err == nil && reply.Status == 0 {
			applied, last = want, time.Now()
		}
	}
}

// hostControl answers what the guest asks of the screen. The switch is read on every request, so
// turning it off takes effect at once.
func hostControl(root, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method != http.MethodPost || (r.URL.Path != "/screen") || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !loadPreferences(root).GuestControl {
			http.Error(w, "avm: 主电脑没有允许子电脑操作它", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if err := r.ParseForm(); err != nil || len(r.PostForm["arg"]) == 0 {
			http.Error(w, "avm: 请求无效", http.StatusBadRequest)
			return
		}
		args := r.PostForm["arg"]
		output, status := useScreen(r.Context(), args)
		// Lets the guest's command say that a picture is not all there is.
		w.Header().Set("X-Avm-Screens", strconv.Itoa(len(screens())))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Avm-Status", strconv.Itoa(status))
		_, _ = w.Write(output)
	})
}

// useScreen answers a screenshot with the picture itself, anything else with
// nothing, and a failure with the reason.
func useScreen(ctx context.Context, args []string) ([]byte, int) {
	action, err := parseScreenAction(args)
	var output []byte
	if err == nil {
		switch action.verb {
		case "list":
			output = listScreens()
		case "shot":
			output, err = screenshot(ctx, action.display)
		default:
			err = operate(action)
		}
	}
	if err != nil {
		return []byte(err.Error() + "\n"), 1
	}
	return output, 0
}

// shellArgs turns what was typed after "avm host" or "avm vm" into zsh
// arguments: one argument is a command line, several are a program and its
// arguments. A login shell gives the usual PATH.
func shellArgs(args []string) []string {
	if len(args) == 1 {
		return []string{"-lc", args[0]}
	}
	return append([]string{"-lc", `exec "$@"`, "avm"}, args...)
}
