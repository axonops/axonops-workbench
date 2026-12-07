package ipc

import (
	"context"
	"fmt"
	"regexp"
)

func init() { RegisterGroup("metadata", metadataGroup) }

// metadataAPI is the part of transform.Service the channels use.
type metadataAPI interface {
	SaveMetadata(ctx context.Context, name, text string) error
	LoadMetadata(ctx context.Context, name string) (string, error)
}

// The Electron renderer also sent the RSA key it had fetched; the Go side
// holds the key and the renderer no longer asks for it, so the field is not
// accepted.
type metadataEncryptPayload struct {
	Text           string `json:"text"`
	KeychainOSName string `json:"keychainOSName"`
}

type metadataDecryptPayload struct {
	RequestID      string `json:"requestID"`
	KeychainOSName string `json:"keychainOSName"`
}

// requestIDRe is what the renderer's random IDs look like; the ID becomes part
// of a reply channel name.
var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func metadataGroup(d *Deps) []Entry { return metadataEntries(d.Transform) }

func metadataEntries(svc metadataAPI) []Entry {
	return []Entry{
		Handle(Spec{
			Channel: "background:text:encrypt", Kind: KindSend, Windows: []string{WindowMain},
			Note:    "call sites changed: the renderer no longer sends an RSA key (Electron background window now breaks)",
			Targets: []string{"transform.Service.SaveMetadata"},
		}, func(ctx context.Context, _ Call, p metadataEncryptPayload) (Result, error) {
			if p.KeychainOSName == "" {
				return Result{}, fmt.Errorf("%w: keychainOSName required", ErrBadPayload)
			}
			return Result{}, svc.SaveMetadata(ctx, p.KeychainOSName, p.Text)
		}),
		Handle(Spec{
			Channel: "background:text:decrypt", Kind: KindSend, Windows: []string{WindowMain},
			Note:    "call sites changed as for encrypt; any failure is answered with an empty text, as before",
			Targets: []string{"transform.Service.LoadMetadata"},
			Replies: []string{"background:text:decrypt:result:*"},
		}, func(ctx context.Context, _ Call, p metadataDecryptPayload) (Result, error) {
			if p.KeychainOSName == "" || !requestIDRe.MatchString(p.RequestID) {
				return Result{}, fmt.Errorf("%w: requestID and keychainOSName required", ErrBadPayload)
			}
			// The caller's callback only runs when a result arrives, and a
			// missing or unreadable blob was always answered with an empty
			// text, so every failure is an empty text.
			text, err := svc.LoadMetadata(ctx, p.KeychainOSName)
			if err != nil {
				text = ""
			}
			return Result{Replies: []Reply{{Channel: "background:text:decrypt:result:" + p.RequestID, Payload: text}}}, nil
		}),
	}
}
