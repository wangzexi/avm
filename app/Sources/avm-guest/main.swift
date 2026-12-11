import Darwin
import Foundation

struct Reply: Codable {
    let status: Int32
    let output: Data
}

func mountSharedFolder() {
    let fm = FileManager.default
    let location = fm.homeDirectoryForCurrentUser.appendingPathComponent("AVMShared", isDirectory: true)
    let desktop = fm.homeDirectoryForCurrentUser.appendingPathComponent("Desktop", isDirectory: true)
    let stateDirectory = fm.homeDirectoryForCurrentUser.appendingPathComponent("Library/Application Support/avm", isDirectory: true)
    let state = stateDirectory.appendingPathComponent("desktop-shares.json")
    removeManagedDesktopShares(location: location, desktop: desktop, state: state, fm: fm)
    let created = mkdir(location.path, 0o700) == 0
    guard created || errno == EEXIST else { return }
    var mounted = false
    defer {
        // In a guest without a shared device, leave no empty folder behind.
        if created && !mounted { _ = rmdir(location.path) }
    }
    guard let values = try? location.resourceValues(forKeys: [.isDirectoryKey, .isSymbolicLinkKey]),
          values.isDirectory == true, values.isSymbolicLink != true else { return }
    let list = Process()
    list.executableURL = URL(fileURLWithPath: "/sbin/mount")
    let output = Pipe()
    list.standardOutput = output
    list.standardError = FileHandle.nullDevice
    if (try? list.run()) != nil {
        let data = output.fileHandleForReading.readDataToEndOfFile()
        list.waitUntilExit()
		mounted = containsVirtioMount(String(decoding: data, as: UTF8.self), location: location)
    }
    if !mounted {
        guard let items = try? fm.contentsOfDirectory(atPath: location.path), items.isEmpty else { return }
        let mount = Process()
        mount.executableURL = URL(fileURLWithPath: "/sbin/mount")
        mount.arguments = ["-t", "virtiofs", "avm-share", location.path]
        mount.standardInput = FileHandle.nullDevice
        mount.standardOutput = FileHandle.nullDevice
        mount.standardError = FileHandle.nullDevice
        guard (try? mount.run()) != nil else { return }
        mount.waitUntilExit()
        mounted = mount.terminationReason == .exit && mount.terminationStatus == 0
    }
    guard mounted else { return }
    createDesktopShares(location: location, desktop: desktop, state: state, fm: fm)
}

signal(SIGPIPE, SIG_IGN)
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
      listen(server, 4) == 0 else { perror("listen"); exit(1) }

DispatchQueue.global(qos: .utility).async { mountSharedFolder() }

let commandSlots = DispatchSemaphore(value: 4)
while true {
    var peer = sockaddr_vm()
    var length = size
    let fd = withUnsafeMutablePointer(to: &peer) { p in
        p.withMemoryRebound(to: sockaddr.self, capacity: 1) { accept(server, $0, &length) }
    }
    guard fd >= 0 else { if errno == EINTR { continue }; perror("accept"); exit(1) }
    guard peer.svm_cid == VMADDR_CID_HOST else { close(fd); continue }
    let io = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
    guard fcntl(fd, F_SETFD, FD_CLOEXEC) == 0 else { try? io.close(); continue }
    guard commandSlots.wait(timeout: .now()) == .success else {
        let reply = Reply(status: 125, output: Data("Guest Agent is busy. Retry after a command finishes.\n".utf8))
        if let bytes = try? JSONEncoder().encode(reply) { try? io.write(contentsOf: bytes) }
        try? io.close()
        continue
    }
    DispatchQueue.global(qos: .userInitiated).async {
        defer { commandSlots.signal() }
        runCommand(io)
    }
}

func runCommand(_ io: FileHandle) {
    defer { try? io.close() }
    do {
        var timeout = timeval(tv_sec: 5, tv_usec: 0)
        guard setsockopt(io.fileDescriptor, SOL_SOCKET, SO_RCVTIMEO, &timeout,
                         socklen_t(MemoryLayout<timeval>.size)) == 0 else {
            throw POSIXError(.EIO)
        }
        var request = Data()
        var complete = false
        while request.count < 65536, let byte = try io.read(upToCount: 1), !byte.isEmpty {
            if byte.first == 10 {
                complete = true
                break
            }
            request.append(byte)
        }
        guard complete else { throw POSIXError(.EBADMSG) }
        let args = try JSONDecoder().decode([String].self, from: request)
        guard let command = args.first, command.hasPrefix("/") else { throw CocoaError(.fileReadInvalidFileName) }
        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: command)
        proc.arguments = Array(args.dropFirst())
        proc.standardInput = FileHandle.nullDevice
        let pipe = Pipe()
        proc.standardOutput = pipe
        proc.standardError = pipe
        try proc.run()
        var output = Data()
        while let chunk = try pipe.fileHandleForReading.read(upToCount: 8192), !chunk.isEmpty {
            if output.count + chunk.count > 8 * 1024 * 1024 {
                proc.terminate()
                try pipe.fileHandleForReading.close()
                throw CocoaError(.fileReadTooLarge)
            }
            output.append(chunk)
        }
        proc.waitUntilExit()
        let status = proc.terminationReason == .exit ? proc.terminationStatus : 128 + proc.terminationStatus
        try io.write(contentsOf: JSONEncoder().encode(Reply(status: status, output: output)))
    } catch {
        try? io.write(contentsOf: JSONEncoder().encode(Reply(status: 125, output: Data("\(error)\n".utf8))))
    }
}
