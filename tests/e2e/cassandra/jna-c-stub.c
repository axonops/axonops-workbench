/*
 * A stand-in for the C library Cassandra 5.0 binds through JNA
 * (org.apache.cassandra.utils.NativeLibraryLinux), for the e2e Windows
 * runner only: Cassandra has no Windows native layer and will not start
 * unless every one of these functions can be bound. They are all optional
 * to Cassandra, so they do nothing: memory locking and cache hints
 * "succeed", and opening a directory to sync it fails, which Cassandra
 * already handles. Java long is 64-bit; C long on Windows is 32-bit, hence
 * int64_t. Built by start-windows.sh with the runner's MinGW gcc.
 */
#include <stdint.h>

/* From kernel32, declared here so no Windows headers are needed. */
__declspec(dllimport) unsigned long __stdcall GetCurrentProcessId(void);

#define EXPORT __declspec(dllexport)

EXPORT int mlockall(int flags) { (void)flags; return 0; }
EXPORT int munlockall(void) { return 0; }
EXPORT int fcntl(int fd, int cmd, int64_t arg) { (void)fd; (void)cmd; (void)arg; return 0; }
EXPORT int posix_fadvise(int fd, int64_t offset, int len, int advice) { (void)fd; (void)offset; (void)len; (void)advice; return 0; }
EXPORT int open(const char *path, int flags) { (void)path; (void)flags; return -1; }
EXPORT int fsync(int fd) { (void)fd; return 0; }
EXPORT int close(int fd) { (void)fd; return 0; }
EXPORT const char *strerror(int errnum) { (void)errnum; return "not supported on Windows"; }
EXPORT int64_t getpid(void) { return (int64_t)GetCurrentProcessId(); }
