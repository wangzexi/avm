import Foundation

func containsVirtioMount(_ text: String, location: URL) -> Bool {
    return text.split(separator: "\n").contains { line in
        line.contains(" on \(location.path) (") && line.lowercased().contains("virtiofs")
    }
}

func removeManagedDesktopShares(location: URL, desktop: URL, state: URL, fm: FileManager = .default) {
    if let data = try? Data(contentsOf: state), let old = try? JSONDecoder().decode([String: String].self, from: data) {
        for (name, target) in old where !name.contains("/") && target.hasPrefix(location.path + "/") {
            let link = desktop.appendingPathComponent(name)
            if (try? fm.destinationOfSymbolicLink(atPath: link.path)) == target {
                try? fm.removeItem(at: link)
            }
        }
    }
    try? fm.removeItem(at: state)
}

func createDesktopShares(location: URL, desktop: URL, state: URL, fm: FileManager = .default) {
    guard let names = try? fm.contentsOfDirectory(atPath: location.path) else { return }
    var links: [String: String] = [:]
    for name in names where !name.hasPrefix(".") && !name.contains("/") {
        let link = desktop.appendingPathComponent(name)
        let target = location.appendingPathComponent(name).path
        do {
            try fm.createSymbolicLink(atPath: link.path, withDestinationPath: target)
            links[name] = target
        } catch { continue }
    }
    if !links.isEmpty, let data = try? JSONEncoder().encode(links) {
        try? fm.createDirectory(at: state.deletingLastPathComponent(), withIntermediateDirectories: true)
        try? data.write(to: state, options: .atomic)
    }
}
