// Package transform holds the work the Electron app ran in its hidden
// "background" window that no other Go service covers. Four relays were left
// there after ssh-tunnel (ssh2), RSA (node-rsa) and the files service were
// ported:
//
//   - detect-differentiation: a positional, line by line comparison of two
//     texts (the cqlsh metadata check), see DetectDifferences. The window used
//     npm diff, but only diffSentences, and only on lines stripped of all
//     whitespace, where it reduces to "are the two lines different".
//   - blob:read-convert: a file turned into a 0x hex string for a BLOB column,
//     see ReadBlobHex. The file comes from a dialog grant, not a path.
//   - blob:convert-write: a hex string turned into a preview file in the
//     temporary folder, see WriteBlobPreview. The caller gets a folder name and
//     file name; the OS "open" is not part of this package. The file type
//     allowlist is not a protective boundary: files.Service can write any name
//     into the temp root. The future opener must open only names this package
//     created (re-check preview_item_<16 hex>.<allowlisted type>) and must not
//     trust a name supplied by the webview.
//   - background:text:encrypt and background:text:decrypt with a keychain
//     name: encrypt, gzip, base64 and write internal_data/<name>.blob, and the
//     way back, see SaveMetadata and LoadMetadata. The cipher and the gzip
//     (with its decompression limit) are crypto.Manager.SealBlob and
//     OpenBlob; the sandboxed file is the files service. This package only
//     composes them and validates the name.
//
// Manager is for Go code. Service is the only type meant to be bound to the
// webview. Each call runs in its own goroutine, at most Limits.MaxConcurrent
// at a time, under a timeout and the caller's context. A call that gives up
// (context done, timeout) returns at once; its slot is freed only when the
// worker really ends, so abandoned work cannot pile up past the bound.
//
// Errors are the sentinels in errors.go and the context errors. They never
// carry text, paths, grant tokens or key material.
package transform
