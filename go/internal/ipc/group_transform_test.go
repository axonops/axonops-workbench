package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/axonops/axonops-workbench/go/internal/services/logging"
	"github.com/axonops/axonops-workbench/go/internal/services/transform"
)

type fakeTransform struct {
	diffs   []transform.Difference
	diffErr error
	hex     string
	hexErr  error
	grants  []string
	limits  []int64
	texts   [][2]string
}

func (f *fakeTransform) DetectDifferences(_ context.Context, o, n string) ([]transform.Difference, error) {
	f.texts = append(f.texts, [2]string{o, n})
	return f.diffs, f.diffErr
}

func (f *fakeTransform) ReadBlobHex(_ context.Context, g string, max int64) (string, error) {
	f.limits = append(f.limits, max)
	f.grants = append(f.grants, g)
	return f.hex, f.hexErr
}

func sendT(t *testing.T, svc *Service, channel, body string) ([]Reply, error) {
	t.Helper()
	return svc.Send(context.Background(), channel, json.RawMessage(body))
}

const grantTok = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestTransform_DetectDifferentiationAnswersOnTheRequestChannel(t *testing.T) {
	f := &fakeTransform{diffs: []transform.Difference{{Number: 1, Content: "b", Type: "CHANGE"}}}
	svc := serviceOf(t, WindowMain, transformEntries(f, nil))
	rep, err := sendT(t, svc, DetectDifferentiation, `{"requestID":"req1","oldText":"a\nb","newText":"a\nc"}`)
	if err != nil || len(rep) != 1 || rep[0].Channel != "detect-differentiation:result:req1" {
		t.Fatalf("%v %v", rep, err)
	}
	if got := asJSON(t, rep[0].Payload); got != `{"result":[{"number":1,"content":"b","type":"CHANGE"}],"requestID":"req1"}` {
		t.Fatalf("%s", got)
	}
	if f.texts[0] != [2]string{"a\nb", "a\nc"} {
		t.Fatalf("texts %v", f.texts)
	}
}

func TestTransform_DetectDifferentiationFailureStillAnswersAnEmptyResult(t *testing.T) {
	for name, f := range map[string]*fakeTransform{
		"too large": {diffErr: transform.ErrTooLarge},
		"nil list":  {},
		"io":        {diffErr: errors.New("/home/u/secret")},
	} {
		t.Run(name, func(t *testing.T) {
			svc := serviceOf(t, WindowMain, transformEntries(f, nil))
			rep, err := sendT(t, svc, DetectDifferentiation, `{"requestID":"req1","oldText":"a","newText":"b"}`)
			if err != nil {
				t.Fatal(err)
			}
			if got := asJSON(t, rep[0].Payload); got != `{"result":[],"requestID":"req1"}` {
				t.Fatalf("%s", got)
			}
		})
	}
	// No service at all answers the same.
	svc := serviceOf(t, WindowMain, transformEntries(nil, nil))
	rep, err := sendT(t, svc, DetectDifferentiation, `{"requestID":"r","oldText":"","newText":""}`)
	if err != nil || asJSON(t, rep[0].Payload) != `{"result":[],"requestID":"r"}` {
		t.Fatalf("%v %v", rep, err)
	}
}

func TestTransform_DetectDifferentiationRefusesABadRequestID(t *testing.T) {
	svc := serviceOf(t, WindowMain, transformEntries(&fakeTransform{}, nil))
	for _, id := range []string{"", "a:b", "a b", "../x", strings.Repeat("a", 65)} {
		body := `{"requestID":` + quote(id) + `,"oldText":"","newText":""}`
		if _, err := sendT(t, svc, DetectDifferentiation, body); !errors.Is(err, ErrBadPayload) {
			t.Errorf("id %q: %v", id, err)
		}
	}
	for _, body := range []string{`{"requestID":"r","oldText":1,"newText":""}`, `{"requestID":"r","oldText":"","newText":"","x":1}`, `[]`} {
		if _, err := sendT(t, svc, DetectDifferentiation, body); !errors.Is(err, ErrBadPayload) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestTransform_ChannelsAreForTheMainWindowOnly(t *testing.T) {
	svc := serviceOf(t, WindowIntro, transformEntries(&fakeTransform{}, nil))
	for _, ch := range []string{DetectDifferentiation, BlobReadConvert} {
		if _, err := sendT(t, svc, ch, `{"requestID":"r"}`); !errors.Is(err, ErrForbiddenWindow) {
			t.Errorf("%s: %v", ch, err)
		}
	}
}

func TestTransform_BlobReadConvertAnswersHexAndUsesTheGrant(t *testing.T) {
	f := &fakeTransform{hex: "0xdeadbeef"}
	svc := serviceOf(t, WindowMain, transformEntries(f, nil))
	rep, err := sendT(t, svc, BlobReadConvert, `{"requestID":"req2","grant":"`+grantTok+`"}`)
	if err != nil || rep[0].Channel != "blob:read-convert:result:req2" {
		t.Fatalf("%v %v", rep, err)
	}
	if got := asJSON(t, rep[0].Payload); got != `{"itemHEXString":"0xdeadbeef","requestID":"req2"}` {
		t.Fatalf("%s", got)
	}
	if len(f.grants) != 1 || f.grants[0] != grantTok {
		t.Fatalf("grants %v", f.grants)
	}
}

func TestTransform_BlobReadConvertFailuresAnswerAnEmptyText(t *testing.T) {
	for name, err := range map[string]error{
		"not found": transform.ErrNotFound, "bad grant": transform.ErrGrant, "io": transform.ErrIO, "other": errors.New("/etc/passwd"),
	} {
		t.Run(name, func(t *testing.T) {
			svc := serviceOf(t, WindowMain, transformEntries(&fakeTransform{hexErr: err}, nil))
			rep, serr := sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`"}`)
			if serr != nil {
				t.Fatal(serr)
			}
			if got := asJSON(t, rep[0].Payload); got != `{"itemHEXString":"","requestID":"r"}` {
				t.Fatalf("%s", got)
			}
		})
	}
}

func TestTransform_BlobReadConvertSizeLimits(t *testing.T) {
	// The page's limit goes to the service, which enforces it before reading;
	// its answer is the flag the page shows a toast for.
	f := &fakeTransform{hexErr: transform.ErrTooLarge}
	svc := serviceOf(t, WindowMain, transformEntries(f, nil))
	rep, _ := sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`","maxBytes":3}`)
	if got := asJSON(t, rep[0].Payload); got != `{"itemHEXString":"","requestID":"r","tooLarge":true}` {
		t.Fatalf("%s", got)
	}
	f.hexErr, f.hex = nil, "0xdeadbeef"
	rep, _ = sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`","maxBytes":4}`)
	if got := asJSON(t, rep[0].Payload); got != `{"itemHEXString":"0xdeadbeef","requestID":"r"}` {
		t.Fatalf("%s", got)
	}
	if !reflect.DeepEqual(f.limits, []int64{3, 4}) {
		t.Fatalf("limits passed on: %v", f.limits)
	}
	// The service's own cap is reported the same way.
	svc = serviceOf(t, WindowMain, transformEntries(&fakeTransform{hexErr: transform.ErrTooLarge}, nil))
	rep, _ = sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`"}`)
	if got := asJSON(t, rep[0].Payload); got != `{"itemHEXString":"","requestID":"r","tooLarge":true}` {
		t.Fatalf("%s", got)
	}
}

func TestTransform_BlobReadConvertLogsANonSizeFailure(t *testing.T) {
	lg := &fakeLogger{}
	svc := serviceOf(t, WindowMain, transformEntries(&fakeTransform{hexErr: transform.ErrIO}, lg))
	if _, err := sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`"}`); err != nil {
		t.Fatal(err)
	}
	if len(lg.entries) != 1 || lg.entries[0].Type != "error" || !strings.Contains(lg.entries[0].Log, transform.ErrIO.Error()) || strings.Contains(lg.entries[0].Log, grantTok) {
		t.Fatalf("log %+v", lg.entries)
	}
	lg.entries = nil
	svc = serviceOf(t, WindowMain, transformEntries(&fakeTransform{hexErr: transform.ErrTooLarge}, lg))
	if _, err := sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`"}`); err != nil || len(lg.entries) != 0 {
		t.Fatalf("a size refusal was logged: %+v, %v", lg.entries, err)
	}
}

type fakeLogger struct{ entries []logging.Entry }

func (f *fakeLogger) Add(_ context.Context, e logging.Entry) error {
	f.entries = append(f.entries, e)
	return nil
}

func TestTransform_BlobReadConvertRefusesBadPayloads(t *testing.T) {
	svc := serviceOf(t, WindowMain, transformEntries(&fakeTransform{hex: "0x"}, nil))
	for name, body := range map[string]string{
		"a path instead of a grant": `{"requestID":"r","itemPath":"/etc/passwd"}`,
		"a path as the grant":       `{"requestID":"r","grant":"/etc/passwd"}`,
		"no grant":                  `{"requestID":"r"}`,
		"bad id":                    `{"requestID":"a:b","grant":"` + grantTok + `"}`,
		"negative limit":            `{"requestID":"r","grant":"` + grantTok + `","maxBytes":-1}`,
		"long grant":                `{"requestID":"r","grant":"` + strings.Repeat("a", 130) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := sendT(t, svc, BlobReadConvert, body); !errors.Is(err, ErrBadPayload) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestTransform_BlobReadConvertDoesNotEchoTheGrantOrPath(t *testing.T) {
	svc := serviceOf(t, WindowMain, transformEntries(&fakeTransform{hexErr: errors.New("open /home/u/key: denied")}, nil))
	rep, _ := sendT(t, svc, BlobReadConvert, `{"requestID":"r","grant":"`+grantTok+`"}`)
	if s := asJSON(t, rep[0].Payload); strings.Contains(s, grantTok) || strings.Contains(s, "/home") {
		t.Fatalf("%s", s)
	}
}
