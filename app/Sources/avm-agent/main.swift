import Darwin
import Foundation

// The agent only carries processes: what to run is decided by the host, because
// a guest keeps the agent it was created with.
signal(SIGPIPE, SIG_IGN)
// For tests: one session on the socket given as standard input.
if CommandLine.arguments.dropFirst() == ["--stdio"] {
    serve(0)
    exit(0)
}
let server = socket(AF_VSOCK, SOCK_STREAM, 0)
guard server >= 0 else { perror("vsock"); exit(1) }
guard fcntl(server, F_SETFD, FD_CLOEXEC) == 0 else { perror("fcntl"); exit(1) }
var address = sockaddr_vm()
address.svm_len = UInt8(MemoryLayout<sockaddr_vm>.size)
address.svm_family = sa_family_t(AF_VSOCK)
address.svm_port = 4050
address.svm_cid = VMADDR_CID_ANY
let size = socklen_t(address.svm_len)
guard withUnsafePointer(to: &address, { $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { bind(server, $0, size) } }) == 0,
      listen(server, 64) == 0 else { perror("listen"); exit(1) }

while true {
    var peer = sockaddr_vm()
    var length = size
    let fd = withUnsafeMutablePointer(to: &peer) { p in
        p.withMemoryRebound(to: sockaddr.self, capacity: 1) { accept(server, $0, &length) }
    }
    guard fd >= 0 else { if errno == EINTR { continue }; perror("accept"); exit(1) }
    guard peer.svm_cid == VMADDR_CID_HOST, fcntl(fd, F_SETFD, FD_CLOEXEC) == 0 else { close(fd); continue }
    // Threads rather than a queue: sessions wait, and a queue has few workers.
    Thread.detachNewThread { serve(fd) }
}
