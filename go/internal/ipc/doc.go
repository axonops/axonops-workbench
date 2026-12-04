// Package ipc carries the Electron renderer's channel-based IPC (send, on and
// invoke with string channel names) over Wails bound calls.
//
// One bound Service, with two methods (Invoke and Send), is the whole surface
// the webview can call. Each channel is a registry entry: the exact channel
// name, whether it is an invoke or a send, the bound service methods it calls,
// a timeout, and a handler that adapts the renderer's payload to the Go
// service and the service's answer back to the shape the renderer expects.
// Payload shapes are therefore handled and tested in Go; the JavaScript shim
// only moves JSON.
//
// Replies. The renderer answers its own requests with a second channel
// (for example "pty:test-connection:<requestID>"). A handler returns those
// replies with its result, and the shim dispatches them to the page's local
// listeners. Events are used only for messages the Go side starts (a Push to
// a window).
//
// The package does not import Wails: the windows, the event emitter and the
// identity of the calling window are supplied through Host and
// WindowResolver, so the registry can be tested, and vetted for every GOOS,
// without a webview.
//
// Channel groups live in their own files and add themselves with
// RegisterGroup from an init function, so a new group needs no change to the
// application's main package.
package ipc
