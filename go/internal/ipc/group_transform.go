package ipc

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/axonops/axonops-workbench/go/internal/services/logging"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

// The two jobs Electron ran in its hidden background window and relayed
// through the main process. Each is a send whose answer goes to a channel the
// page names with a request ID:
//
//	detect-differentiation {requestID, oldText, newText}
//	  -> detect-differentiation:result:<requestID> {result: [{number, content, type}], requestID}
//	blob:read-convert {requestID, grant, maxBytes?}
//	  -> blob:read-convert:result:<requestID> {itemHEXString, requestID, tooLarge?}
//
// The blob call carries a grant from an open dialog, not a path: Electron's
// page handed the main process a path to read, which the Go build never has.
// A failure is an answer, as it was in Electron (an empty result, an empty
// hex text), so the callback that waits on the channel always runs.
const (
	DetectDifferentiation = "detect-differentiation"
	BlobReadConvert       = "blob:read-convert"
)

const (
	// The texts are capped by the transform manager (2 MiB each); the payload
	// holds both, with escaping.
	detectMaxPayload = 8 << 20
	blobMaxPayload   = 2 << 10
)

type transformAPI interface {
	DetectDifferences(ctx context.Context, oldText, newText string) ([]transform.Difference, error)
	ReadBlobHex(ctx context.Context, grant string, maxBytes int64) (string, error)
}

func init() { RegisterGroup("transform", transformGroup) }

// blobLogger is the part of logging.Service the blob channel writes to.
type blobLogger interface {
	Add(ctx context.Context, e logging.Entry) error
}

func transformGroup(d *Deps) []Entry {
	// A nil service pointer in an interface is not a nil interface.
	var lg blobLogger
	if d.Logging != nil {
		lg = d.Logging
	}
	if d.Transform == nil {
		return transformEntries(nil, lg)
	}
	return transformEntries(d.Transform, lg)
}

type detectPayload struct {
	RequestID string `json:"requestID"`
	OldText   string `json:"oldText"`
	NewText   string `json:"newText"`
}

type detectAnswer struct {
	Result    []transform.Difference `json:"result"`
	RequestID string                 `json:"requestID"`
}

type blobPayload struct {
	RequestID string `json:"requestID"`
	Grant     string `json:"grant"`
	// MaxBytes is the page's size limit for an uploaded item (the config's
	// insertBlobSize); a file over it is not read. The service's own cap
	// applies whatever it says.
	MaxBytes int64 `json:"maxBytes"`
}

type blobAnswer struct {
	ItemHEXString string `json:"itemHEXString"`
	RequestID     string `json:"requestID"`
	TooLarge      bool   `json:"tooLarge,omitempty"`
}

func transformEntries(svc transformAPI, lg blobLogger) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: DetectDifferentiation, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: detectMaxPayload,
			Targets: []string{"transform.Service.DetectDifferences"},
			Replies: []string{"detect-differentiation:result:*"},
			Note:    "answers on the result channel of the request ID; texts over the service's cap answer an empty result",
		}, func(ctx context.Context, _ Call, p detectPayload) (Result, error) {
			if !cqlIDRe.MatchString(p.RequestID) {
				return Result{}, ErrBadPayload
			}
			out := []transform.Difference{}
			if svc != nil {
				if res, err := svc.DetectDifferences(ctx, p.OldText, p.NewText); err == nil && res != nil {
					out = res
				} else if cerr := ctx.Err(); cerr != nil {
					return Result{}, cerr
				}
			}
			return Result{Replies: []Reply{{
				Channel: "detect-differentiation:result:" + p.RequestID,
				Payload: detectAnswer{Result: out, RequestID: p.RequestID},
			}}}, nil
		}),
		Handle(Spec{
			Channel: BlobReadConvert, Kind: KindSend, Windows: []string{WindowMain}, MaxPayload: blobMaxPayload,
			Timeout: grantWriteTimeout,
			Targets: []string{"transform.Service.ReadBlobHex"},
			Replies: []string{"blob:read-convert:result:*"},
			Note: "reads the file an open-dialog grant stands for (the grant is used up) and answers 0x and hex; any failure " +
				"answers an empty text, a file over maxBytes or the service's cap answers tooLarge",
		}, func(ctx context.Context, _ Call, p blobPayload) (Result, error) {
			if !cqlIDRe.MatchString(p.RequestID) || !isGrantToken(p.Grant) || p.MaxBytes < 0 {
				return Result{}, ErrBadPayload
			}
			ans := blobAnswer{RequestID: p.RequestID}
			if svc == nil {
				return blobResult(ans), nil
			}
			hexText, err := svc.ReadBlobHex(ctx, p.Grant, p.MaxBytes)
			switch {
			case err == nil:
				ans.ItemHEXString = hexText
			case errors.Is(err, transform.ErrTooLarge):
				ans.TooLarge = true
			case ctx.Err() != nil:
				return Result{}, ctx.Err()
			default:
				// The page gets the empty answer Electron gave. The error is
				// one of the service's own, with no path in it.
				if lg != nil {
					_ = lg.Add(ctx, logging.Entry{Type: "error", Log: "Could not read a file for a blob. Details: " + err.Error()})
				}
			}
			return blobResult(ans), nil
		}),
	}
}

func blobResult(a blobAnswer) Result {
	return Result{Replies: []Reply{{Channel: "blob:read-convert:result:" + a.RequestID, Payload: a}}}
}

// isGrantToken accepts what a dialog grant's token looks like (hex). The files
// service decides whether it is a live grant.
func isGrantToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
