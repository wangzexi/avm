import AppKit
import Foundation

struct Check: Error { let message: String }
let cli = URL(fileURLWithPath: CommandLine.arguments[1])
let useMenu = CommandLine.arguments.dropFirst(2).contains("--menu")

func transfer(_ direction: String, menuItem: String) throws {
    if useMenu {
        print("Choose Clipboard → \(menuItem), then press Return here.")
        guard readLine() != nil else { throw Check(message: "Menu verification ended before confirmation") }
    } else {
        _ = try run(["clipboard", direction])
    }
}
func run(_ args: [String]) throws -> Data {
    let p = Process()
    p.executableURL = cli
    p.arguments = args
    let pipe = Pipe()
    p.standardOutput = pipe
    try p.run()
    let data = pipe.fileHandleForReading.readDataToEndOfFile()
    p.waitUntilExit()
    guard p.terminationStatus == 0 else { throw Check(message: "AVM command failed: \(p.terminationStatus)") }
    return data
}

func verify() throws {
    let board = NSPasteboard.general
    let saved = (board.pasteboardItems ?? []).map { item in
        item.types.compactMap { type in item.data(forType: type).map { (type, $0) } }
    }
    let guestBefore = try run(["exec", "--", "/usr/bin/pbpaste", "-Prefer", "txt"])
    let a = "AVM host → guest \(UUID())\n中文"
    let b = "AVM guest → host \(UUID())\n中文"
    defer {
        if [a, b].contains(board.string(forType: .string) ?? "") {
            board.clearContents()
            if !saved.isEmpty {
                _ = board.writeObjects(saved.map { payload in
                    let item = NSPasteboardItem()
                    for (type, data) in payload { item.setData(data, forType: type) }
                    return item
                })
            }
        }
        if let text = String(data: guestBefore, encoding: .utf8) {
            _ = try? run(["exec", "--", "/bin/sh", "-c", "printf '%s' \"$1\" | /usr/bin/pbcopy", "avm", text])
        }
    }
    board.clearContents()
    guard board.setString(a, forType: .string) else { throw Check(message: "Failed to seed host pasteboard") }
    try transfer("push", menuItem: "Send Text to Guest")
    guard try run(["exec", "--", "/usr/bin/pbpaste", "-Prefer", "txt"]) == Data(a.utf8) else {
        throw Check(message: "Host text did not reach guest")
    }
    _ = try run(["exec", "--", "/bin/sh", "-c", "printf '%s' \"$1\" | /usr/bin/pbcopy", "avm", b])
    try transfer("pull", menuItem: "Get Text from Guest")
    guard board.string(forType: .string) == b else { throw Check(message: "Guest text did not reach host") }
    print("PASS: AVM clipboard in both directions (UTF-8 and newline)")
}
do { try verify() } catch { print(error); exit(1) }
