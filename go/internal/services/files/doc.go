// Package files gives the webview controlled access to the local filesystem.
//
// The Electron renderer called Node's fs with absolute paths it built itself.
// A webview must not be able to do that: every exported method of a bound
// service is callable by a compromised renderer. Two kinds of access exist
// instead.
//
// Roots. A root is a folder owned by the app (workspaces, local clusters,
// the encrypted metadata blobs, logs, a private temp folder). Operations
// take a root name and a relative slash-separated path. The path is checked
// (no absolute paths, no "..", no backslashes, no control characters, size
// and depth caps) and the operation then runs through os.Root, so the kernel
// refuses symlinks that lead out of the root. The final path component is
// opened with O_NOFOLLOW where the platform has it, and only regular files
// and directories are touched.
//
// Grants. A file or folder the user picks in a native dialog (implemented by
// the shell behind the Dialogs interface) is never returned as a path. The
// webview gets an opaque, single-use, short-lived token bound to that one
// file or folder and passes it back to read it, write it, or copy it from or
// to a root. A token that was already used, has expired or was never issued
// all fail with ErrGrant.
//
// A save grant may only replace a file that already existed when the user
// picked it (the dialog showed it to them). The shell cannot be trusted to
// have asked for confirmation: Wails v3.1.0 sets no overwrite confirmation on
// its GTK3 save dialog and relies on the platform default on Windows and
// macOS. A file that appears after the pick is ErrExists.
//
// "Must not exist" checks (Rename, Copy destinations, saving over a file that
// was absent at the pick) are atomic on Linux, where the kernel enforces them
// with renameat2(RENAME_NOREPLACE) or exclusive creation. On other platforms
// the check before a rename is advisory: a file created in the window between
// the check and the rename is replaced.
//
// Names are also checked for Windows: a component ending in a dot or a space,
// a DOS device name (CON, NUL, COM1 ..., with or without an extension), a
// colon (alternate data streams) or one of <>"|?* is refused there, because
// os.Root works on the exact name while Win32 callers normalise it.
//
// A folder grant also carries display text (DisplayPath): "~" and what lies
// below the home folder, or an ellipsis and the folder's name when it is
// elsewhere. It is for showing only, is never accepted back, and has markup
// characters and controls replaced.
//
// A folder the user picked and Go code kept (a workspace) is registered again
// with RestoreRoot, which checks it as AdoptFolder did: links resolved, a
// folder when it exists, not the app's own folders, not nested in or around
// another kept folder. A folder that is missing is kept and unreadable. The
// stale temp sweep goes four folder levels down in each writable root and
// does not follow links.
//
// RemoveTree has no size limit worth the name (a large workspace must be
// deletable). It deletes depth-first in bounded batches, never follows a
// symlink, and per call stops with ErrTooMany after Limits.MaxRemoveEntries
// deletions or past Limits.MaxRemoveDepth levels. Stopping, like context
// cancellation, leaves the part already deleted deleted; calling it again
// continues.
//
// Manager is for Go code: it can add roots (for example a workspace folder
// the user chose earlier) and sweep stale temp files. Service is the narrow
// facade bound to the webview. No method of either returns an absolute path.
//
// Roots by layout (see DefaultRoots):
//
//	workspaces     <base>/data/workspaces      read-write
//	localclusters  <base>/data/localclusters   read-write
//	internalData   <base>/internal_data        read-write, *.blob files only
//	logs           the logging service folder  read-only
//	temp           a private per-run folder    read-write
//
// where <base> is config.ResolveBase. <base>/config is deliberately not a
// root: app-config.cfg is only reachable through the config service and its
// allow-list.
package files
