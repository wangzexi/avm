package profile

// RestartStatus is how the VM process asks the launcher to start it again. It
// cannot replace itself: on macOS a Go program using cgo can hang forever in
// exec.
const RestartStatus = 75

// SetupOpenStatus 只用于用户在首次配置页点击「打开子电脑」。
const SetupOpenStatus = 76
