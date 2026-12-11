package profile

// RestartStatus is how the VM process asks the launcher to start it again. It
// cannot replace itself: on macOS a Go program using cgo can hang forever in
// exec.
const RestartStatus = 75
