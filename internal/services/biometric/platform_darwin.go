//go:build darwin && cgo

package biometric

/*
#cgo CFLAGS: -x objective-c -fno-objc-arc
#cgo LDFLAGS: -framework Foundation -framework LocalAuthentication
#include <stdlib.h>
#import <Foundation/Foundation.h>
#import <LocalAuthentication/LocalAuthentication.h>

static int wb_bio_available(void) {
	int ok = 0;
	@autoreleasepool {
		LAContext *c = [[LAContext alloc] init];
		NSError *e = nil;
		ok = [c canEvaluatePolicy:LAPolicyDeviceOwnerAuthenticationWithBiometrics error:&e] ? 1 : 0;
		[c release];
	}
	return ok;
}

static void *wb_bio_new(void) {
	return (void *)[[LAContext alloc] init];
}

// The policy accepts Touch ID and falls back to the account password, so a
// closed lid or a locked-out sensor does not lock the person out of their own
// connections.
static long wb_bio_evaluate(void *p, const char *reason) {
	__block long result = LAErrorSystemCancel;
	@autoreleasepool {
		LAContext *c = (LAContext *)p;
		dispatch_semaphore_t done = dispatch_semaphore_create(0);
		NSString *r = [NSString stringWithUTF8String:reason];
		[c evaluatePolicy:LAPolicyDeviceOwnerAuthentication
		  localizedReason:r
		            reply:^(BOOL success, NSError *error) {
			// Only success passes: a failure without an LAError code is a failure.
			if (success) {
				result = 0;
			} else if (error != nil && error.code != 0) {
				result = (long)error.code;
			} else {
				result = LAErrorAuthenticationFailed;
			}
			dispatch_semaphore_signal(done);
		}];
		dispatch_semaphore_wait(done, DISPATCH_TIME_FOREVER);
		dispatch_release(done);
	}
	return result;
}

static void wb_bio_invalidate(void *p) {
	[(LAContext *)p invalidate];
}

static void wb_bio_free(void *p) {
	[(LAContext *)p release];
}
*/
import "C"

import (
	"context"
	"sync"
	"time"
	"unsafe"
)

// Platform returns the LocalAuthentication authenticator.
func Platform() Authenticator { return touchID{} }

type touchID struct{}

func (touchID) Available(context.Context) bool { return C.wb_bio_available() == 1 }

func (touchID) Verify(ctx context.Context, reason string) error {
	if ctx.Err() != nil {
		return ErrCanceled
	}
	cr := C.CString(reason)
	la := C.wb_bio_new()
	if la == nil {
		C.free(unsafe.Pointer(cr))
		return ErrUnavailable
	}

	// The evaluation owns the context and the text until it returns, so they
	// are freed there and not when Verify gives up on it.
	// mu orders the free after evaluation against an invalidate on cancel.
	var mu sync.Mutex
	freed := false
	done := make(chan C.long, 1)
	go func() {
		code := C.wb_bio_evaluate(la, cr)
		mu.Lock()
		C.wb_bio_free(la)
		freed = true
		mu.Unlock()
		C.free(unsafe.Pointer(cr))
		done <- code
	}()
	select {
	case code := <-done:
		return laError(int(code))
	case <-ctx.Done():
		// Invalidating the context dismisses the prompt and ends the
		// evaluation with LAErrorAppCancel. Should the system not answer, the
		// caller is not held: the evaluation finishes on its own.
		mu.Lock()
		if !freed {
			C.wb_bio_invalidate(la)
		}
		mu.Unlock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		return ErrCanceled
	}
}

// laError maps an LAError code to the package's errors.
func laError(code int) error {
	switch code {
	case 0:
		return nil
	case -2, -4, -9, -1004: // user, system, app cancel; not interactive
		return ErrCanceled
	case -1, -3, -8: // failed, fallback chosen, biometry locked out
		return ErrFailed
	default: // passcode not set, not available, not enrolled, other
		return ErrUnavailable
	}
}
