import Darwin
import Foundation

// One connection is one process, as with ssh. The host sends a line of JSON,
//   {"argv": ["/bin/zsh", ...], "tty": {"rows": 24, "cols": 80}}   (tty optional)
// and both sides then send frames: a type byte, a 4-byte big-endian length and
// the payload.
//   to the guest:  i stdin, e end of stdin, w window size (rows, cols: 2 bytes each)
//   to the host:   o stdout, r stderr, x exit status (4 bytes)
// Closing the connection before x ends the process.

struct Request: Decodable {
    struct Size: Decodable {
        let rows: UInt16
        let cols: UInt16
    }
    let argv: [String]
    let tty: Size?
}

private let inputFrame = UInt8(ascii: "i")
private let inputEnd = UInt8(ascii: "e")
private let windowSize = UInt8(ascii: "w")
private let outputFrame = UInt8(ascii: "o")
private let errorFrame = UInt8(ascii: "r")
private let exitFrame = UInt8(ascii: "x")

private let chunk = 32 << 10
// Input the process has not taken yet. Beyond this the host is made to wait.
private let pendingLimit = 4 << 20
private let largestFrame = 1 << 20

private func writeAll(_ fd: Int32, _ data: [UInt8]) -> Bool {
    var sent = 0
    while sent < data.count {
        let n = data.withUnsafeBytes { write(fd, $0.baseAddress! + sent, data.count - sent) }
        if n < 0 && errno == EINTR { continue }
        guard n > 0 else { return false }
        sent += n
    }
    return true
}

private func emit(_ fd: Int32, _ type: UInt8, _ payload: [UInt8] = []) -> Bool {
    let n = UInt32(payload.count)
    return writeAll(fd, [type, UInt8(n >> 24), UInt8(n >> 16 & 255), UInt8(n >> 8 & 255), UInt8(n & 255)] + payload)
}

private func readRequest(_ fd: Int32) -> Request? {
    var line = [UInt8]()
    var byte: UInt8 = 0
    while line.count < 4 << 20 {
        let n = read(fd, &byte, 1)
        if n < 0 && errno == EINTR { continue }
        guard n == 1 else { return nil }
        if byte == 10 { return try? JSONDecoder().decode(Request.self, from: Data(line)) }
        line.append(byte)
    }
    return nil
}

private func setSize(_ fd: Int32, rows: UInt16, cols: UInt16) {
    var size = winsize(ws_row: rows, ws_col: cols, ws_xpixel: 0, ws_ypixel: 0)
    _ = ioctl(fd, UInt(0x8008_7467), &size) // TIOCSWINSZ, a macro Swift does not import
}

private struct Child {
    var pid: pid_t = 0
    var input: Int32 = -1
    var output: Int32 = -1
    var error: Int32 = -1
    var terminal = false
    // input and output are both this while they are open.
    var master: Int32 = -1
}

// spawn starts the process as the leader of its own session, so that all of it
// can be ended together.
private func spawn(_ request: Request) -> (Child?, Int32) {
    guard let command = request.argv.first, command.hasPrefix("/") else { return (nil, EINVAL) }
    var child = Child()
    var theirs: [Int32] = []
    var actions: posix_spawn_file_actions_t?
    posix_spawn_file_actions_init(&actions)
    defer {
        posix_spawn_file_actions_destroy(&actions)
        for fd in theirs { close(fd) }
    }
    if let size = request.tty {
        let master = posix_openpt(O_RDWR | O_NOCTTY)
        guard master >= 0 else { return (nil, errno) }
        _ = fcntl(master, F_SETFD, FD_CLOEXEC)
        guard grantpt(master) == 0, unlockpt(master) == 0, let name = ptsname(master) else {
            close(master)
            return (nil, EIO)
        }
        // The size is kept only while the other end is open.
        let ours = open(name, O_RDWR | O_NOCTTY)
        guard ours >= 0 else {
            close(master)
            return (nil, errno)
        }
        _ = fcntl(ours, F_SETFD, FD_CLOEXEC)
        theirs = [ours]
        setSize(ours, rows: size.rows, cols: size.cols)
        // Opened by the new session leader, so it becomes its controlling terminal.
        posix_spawn_file_actions_addopen(&actions, 0, name, O_RDWR, 0)
        posix_spawn_file_actions_adddup2(&actions, 0, 1)
        posix_spawn_file_actions_adddup2(&actions, 0, 2)
        child.input = master
        child.output = master
        child.terminal = true
        child.master = master
    } else {
        var pipes: [[Int32]] = []
        for _ in 0..<3 {
            var ends: [Int32] = [-1, -1]
            guard pipe(&ends) == 0 else {
                for fd in pipes.flatMap({ $0 }) { close(fd) }
                return (nil, errno)
            }
            for fd in ends { _ = fcntl(fd, F_SETFD, FD_CLOEXEC) }
            pipes.append(ends)
        }
        posix_spawn_file_actions_adddup2(&actions, pipes[0][0], 0)
        posix_spawn_file_actions_adddup2(&actions, pipes[1][1], 1)
        posix_spawn_file_actions_adddup2(&actions, pipes[2][1], 2)
        theirs = [pipes[0][0], pipes[1][1], pipes[2][1]]
        child.input = pipes[0][1]
        child.output = pipes[1][0]
        child.error = pipes[2][0]
    }
    var attributes: posix_spawnattr_t?
    posix_spawnattr_init(&attributes)
    defer { posix_spawnattr_destroy(&attributes) }
    // The agent ignores SIGPIPE; what it runs must not.
    var defaults = sigset_t()
    sigemptyset(&defaults)
    sigaddset(&defaults, SIGPIPE)
    posix_spawnattr_setsigdefault(&attributes, &defaults)
    posix_spawnattr_setflags(&attributes, Int16(POSIX_SPAWN_SETSID | POSIX_SPAWN_CLOEXEC_DEFAULT | POSIX_SPAWN_SETSIGDEF))
    var argv = request.argv.map { strdup($0) } + [nil]
    defer { for pointer in argv { free(pointer) } }
    let status = posix_spawn(&child.pid, command, &actions, &attributes, &argv, environ)
    guard status == 0 else {
        close(child.input)
        if !child.terminal { close(child.output); close(child.error) }
        return (nil, status)
    }
    _ = fcntl(child.input, F_SETFL, O_NONBLOCK)
    if child.error >= 0 { _ = fcntl(child.error, F_SETFL, O_NONBLOCK) }
    _ = fcntl(child.output, F_SETFL, O_NONBLOCK)
    return (child, 0)
}

// serve runs one session on a connected socket and closes it.
func serve(_ connection: Int32) {
    defer { close(connection) }
    var limit = timeval(tv_sec: 5, tv_usec: 0)
    _ = setsockopt(connection, SOL_SOCKET, SO_RCVTIMEO, &limit, socklen_t(MemoryLayout<timeval>.size))
    guard let request = readRequest(connection) else { return }
    limit = timeval(tv_sec: 0, tv_usec: 0)
    _ = setsockopt(connection, SOL_SOCKET, SO_RCVTIMEO, &limit, socklen_t(MemoryLayout<timeval>.size))
    let (spawned, failure) = spawn(request)
    guard var child = spawned else {
        let message = "avm-agent: \(request.argv.first ?? ""): \(String(cString: strerror(failure)))\n"
        _ = emit(connection, errorFrame, Array(message.utf8))
        _ = emit(connection, exitFrame, [0, 0, 0, 127])
        return
    }
    var buffer = [UInt8](repeating: 0, count: chunk)
    var received = [UInt8]()
    var pending = [UInt8]()
    var endInput = false
    var status: Int32 = 0
    var reaped = false
    var connected = true
    // Kept apart from child, which forward changes a part of.
    let terminal = child.terminal

    func closeInput() {
        guard child.input >= 0 else { return }
        if !child.terminal { close(child.input) }
        child.input = -1
    }
    // forward passes on what is ready on one of the process's streams.
    func forward(_ fd: inout Int32, _ type: UInt8) -> Bool {
        let n = read(fd, &buffer, buffer.count)
        if n > 0 {
            if !emit(connection, type, Array(buffer[0..<n])) { connected = false }
            return true
        }
        if n < 0 && (errno == EAGAIN || errno == EINTR) { return false }
        // A terminal is closed with the session: input may still be written to it.
        if !terminal { close(fd) }
        fd = -1
        return false
    }

    while connected && !reaped {
        var wanted = [pollfd(fd: connection, events: pending.count < pendingLimit ? Int16(POLLIN) : 0, revents: 0),
                      pollfd(fd: child.output, events: Int16(POLLIN), revents: 0),
                      pollfd(fd: child.error, events: Int16(POLLIN), revents: 0),
                      pollfd(fd: pending.isEmpty ? -1 : child.input, events: Int16(POLLOUT), revents: 0)]
        // Short, because a process can exit while something it started still
        // holds its streams open.
        _ = poll(&wanted, nfds_t(wanted.count), child.output < 0 && child.error < 0 ? 10 : 50)
        // With reading held back, asking to read reports nothing, not even a
        // hangup; asking to write does.
        var peer = wanted[0]
        if pending.count >= pendingLimit {
            peer.events = Int16(POLLOUT)
            _ = poll(&peer, 1, 0)
        }
        if peer.revents & Int16(POLLHUP | POLLERR | POLLNVAL) != 0 {
            connected = false
            break
        }
        if wanted[0].revents & Int16(POLLIN) != 0 {
            let n = read(connection, &buffer, buffer.count)
            if n > 0 {
                received += buffer[0..<n]
            } else if !(n < 0 && errno == EINTR) {
                connected = false
            }
            var used = 0
            while connected && received.count - used >= 5 {
                let length = received[(used + 1)..<(used + 5)].reduce(0) { $0 << 8 | Int($1) }
                if length > largestFrame { connected = false; break }
                if received.count - used - 5 < length { break }
                let payload = received[(used + 5)..<(used + 5 + length)]
                switch received[used] {
                case inputFrame: pending += payload
                case inputEnd: endInput = true
                case windowSize where length == 4 && child.terminal:
                    let b = Array(payload)
                    setSize(child.output, rows: UInt16(b[0]) << 8 | UInt16(b[1]), cols: UInt16(b[2]) << 8 | UInt16(b[3]))
                default: break
                }
                used += 5 + length
            }
            received.removeFirst(used)
        }
        if wanted[1].revents != 0 { _ = forward(&child.output, outputFrame) }
        if wanted[2].revents != 0 { _ = forward(&child.error, errorFrame) }
        if !pending.isEmpty && child.input >= 0 {
            let n = pending.withUnsafeBytes { write(child.input, $0.baseAddress!, min($0.count, chunk)) }
            if n > 0 {
                pending.removeFirst(n)
            } else if n < 0 && errno != EAGAIN && errno != EINTR {
                // The process stopped reading.
                pending = []
                closeInput()
            }
        }
        if child.input < 0 { pending = [] }
        if endInput && pending.isEmpty { closeInput() }
        reaped = waitpid(child.pid, &status, WNOHANG) == child.pid
    }
    if reaped {
        // What the process wrote before exiting; bounded, as something left in
        // the background may go on writing.
        for _ in 0..<256 where connected && child.output >= 0 {
            if !forward(&child.output, outputFrame) { break }
        }
        for _ in 0..<256 where connected && child.error >= 0 {
            if !forward(&child.error, errorFrame) { break }
        }
        let code = status & 0x7f == 0 ? status >> 8 & 0xff : 128 + (status & 0x7f)
        if connected { connected = emit(connection, exitFrame, [0, 0, 0, UInt8(truncatingIfNeeded: code)]) }
    }
    closeInput()
    if child.terminal {
        close(child.master)
    } else {
        if child.output >= 0 { close(child.output) }
        if child.error >= 0 { close(child.error) }
    }
    if !connected {
        // The host went away: end everything the command started.
        _ = kill(-child.pid, SIGHUP)
        for _ in 0..<100 {
            if !reaped { reaped = waitpid(child.pid, &status, WNOHANG) == child.pid }
            if kill(-child.pid, 0) < 0 && errno == ESRCH && reaped { return }
            usleep(10_000)
        }
        _ = kill(-child.pid, SIGKILL)
        if !reaped { _ = waitpid(child.pid, &status, 0) }
    }
}
