import Foundation

@main struct DesktopShareTests {
    static func main() throws {
        let fm = FileManager.default
        let root = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true).appendingPathComponent(UUID().uuidString)
        defer { try? fm.removeItem(at: root) }
        let mounted = root.appendingPathComponent("mount")
        let desktop = root.appendingPathComponent("Desktop")
        let state = root.appendingPathComponent("state/links.json")
        let listing = "virtio-fs on \(mounted.path) (AppleVirtIOFS, nodev, nosuid, mounted by admin)\n"
        guard containsVirtioMount(listing, location: mounted), !containsVirtioMount(listing, location: desktop) else { fatalError("virtiofs mount recognition failed") }
        try fm.createDirectory(at: mounted, withIntermediateDirectories: true)
        try fm.createDirectory(at: desktop, withIntermediateDirectories: true)
        for name in ["文档", "已有文件", "已修改"] { try fm.createDirectory(at: mounted.appendingPathComponent(name), withIntermediateDirectories: false) }
        let protected = desktop.appendingPathComponent("已有文件")
        try Data("keep".utf8).write(to: protected)
        createDesktopShares(location: mounted, desktop: desktop, state: state)
        let first = desktop.appendingPathComponent("文档")
        guard try fm.destinationOfSymbolicLink(atPath: first.path) == mounted.appendingPathComponent("文档").path,
              try Data(contentsOf: protected) == Data("keep".utf8) else { fatalError("link creation or collision protection failed") }
        let changed = desktop.appendingPathComponent("已修改")
        try fm.removeItem(at: changed)
        try fm.createSymbolicLink(atPath: changed.path, withDestinationPath: "/different-user-target")
        removeManagedDesktopShares(location: mounted, desktop: desktop, state: state)
        guard !fm.fileExists(atPath: first.path),
              try fm.destinationOfSymbolicLink(atPath: changed.path) == "/different-user-target",
              try Data(contentsOf: protected) == Data("keep".utf8) else { fatalError("cleanup touched user data or kept a managed link") }
        print("PASS: guest desktop share links, collisions and safe cleanup")
    }
}
