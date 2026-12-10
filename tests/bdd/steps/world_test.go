//go:build bdd

// Package bdd_test binds the Gherkin features under ../features to the public
// API of the config and logging services. Steps only translate Gherkin into
// service calls; every expectation lives in the feature files.
package bdd_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/axonops/axonops-workbench/internal/services/config"
	"github.com/axonops/axonops-workbench/internal/services/cqlai"
	"github.com/axonops/axonops-workbench/internal/services/credits"
	"github.com/axonops/axonops-workbench/internal/services/crypto"
	"github.com/axonops/axonops-workbench/internal/services/docker"
	"github.com/axonops/axonops-workbench/internal/services/files"
	"github.com/axonops/axonops-workbench/internal/services/keychain"
	"github.com/axonops/axonops-workbench/internal/services/logging"
	"github.com/axonops/axonops-workbench/internal/services/sshtunnel"
	"github.com/axonops/axonops-workbench/internal/services/transform"
)

// world is the state of one scenario. godog calls InitializeScenario once per
// scenario, so nothing is shared between scenarios.
type world struct {
	dir     string // per-scenario temp folder
	cleanup []func()

	// config
	cfgPath   string
	newPath   string
	cfg       *config.Store
	cfgLogged bool
	snapshot  []byte // bytes of cfgPath when it was written by a Given step
	hasSnap   bool
	seeded    bool
	upgraded  int
	loaded    *config.File
	value     string
	found     bool
	all       map[string]map[string]string
	resolved  string
	err       error
	opRan     bool

	// second launch
	sl secondLaunchState

	// crypto
	cr cryptoState

	// keychain
	kc keychainState

	// files
	fl filesState

	// sshtunnel
	tun sshState

	// docker
	dk dockerState

	// transform
	tf transformState

	// ipc
	ip  ipcState
	upd updaterState
	cu  customState
	tp  toolPathsState
	sx  scriptsState
	sf  stagedState
	win windowWorld
	lbl *labelRecorder

	// credits
	cd creditsState

	// cqlai
	cq cqlState

	// pty channels
	cqx cqlChannelState

	// COPY and file runs
	xf xferState

	// vault
	vt vaultState

	// outbound HTTPS clients
	hc httpclientState

	// logging
	clock      time.Time
	loc        *time.Location
	logDir     string
	blocker    string
	maxBytes   int64
	linkTarget string
	logger     *logging.Manager
	svc        *logging.Service
	sessions   []string // session file names, in start order
}

var defaultClock = time.Date(2024, time.January, 2, 3, 4, 5, 7*int(time.Millisecond), time.UTC)

func (w *world) onCleanup(f func()) { w.cleanup = append(w.cleanup, f) }

func (w *world) before(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
	*w = world{clock: defaultClock, loc: time.UTC}
	return ctx, nil
}

func (w *world) after(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
	for i := len(w.cleanup) - 1; i >= 0; i-- {
		w.cleanup[i]()
	}
	return ctx, nil
}

// anEmptyWorkbenchFolder creates the scenario's sandbox. Removal is registered
// before anything else can fail.
func (w *world) anEmptyWorkbenchFolder() error {
	dir, err := os.MkdirTemp("", "workbench-bdd-*")
	if err != nil {
		return err
	}
	w.onCleanup(func() { _ = os.RemoveAll(dir) })
	w.dir = dir
	w.cfgPath = filepath.Join(dir, "config", "app-config.cfg")
	w.newPath = filepath.Join(dir, "release", "app-config.cfg")
	w.logDir = filepath.Join(dir, "logs")
	return nil
}

// record stores the outcome of the last operation for the Then steps.
func (w *world) record(err error) error {
	w.err, w.opRan = err, true
	return nil
}

func (w *world) theOperationSucceeds() error {
	if !w.opRan {
		return errors.New("no operation has been performed in this scenario")
	}
	if w.err != nil {
		return fmt.Errorf("expected success, got error: %w", w.err)
	}
	return nil
}

func (w *world) theOperationFails() error {
	if !w.opRan {
		return errors.New("no operation has been performed in this scenario")
	}
	if w.err == nil {
		return errors.New("expected an error, but the operation succeeded")
	}
	return nil
}

// failureKinds maps the consumer-language phrase to the sentinel the service
// promises to wrap, so steps never match on message text.
var failureKinds = map[string]error{
	"a parse error":             config.ErrParse,
	"a missing section error":   config.ErrNoSection,
	"an invalid value error":    config.ErrInvalid,
	"an interpolation error":    config.ErrInterpolation,
	"an invalid session error":  logging.ErrInvalid,
	"a missing file error":      fs.ErrNotExist,
	"an unavailable file error": config.ErrUnavailable,
	"a rejected setting error":  config.ErrNotAllowed,
	"an io error":               logging.ErrIO,
	"a cancelled error":         context.Canceled,

	"an invalid ciphertext error": crypto.ErrInvalidCiphertext,
	"an input too large error":    crypto.ErrTooLarge,
	"a key not found error":       crypto.ErrKeyNotFound,
	"a key store error":           crypto.ErrKeyStore,
	"an invalid key error":        crypto.ErrInvalidKey,

	"a keychain not found error":       keychain.ErrNotFound,
	"an invalid slot error":            keychain.ErrInvalidSlot,
	"an invalid connection id error":   keychain.ErrInvalidID,
	"a rejected keychain value error":  keychain.ErrInvalidValue,
	"a keychain value too large error": keychain.ErrTooLarge,
	"a keychain unavailable error":     keychain.ErrUnavailable,

	"an invalid path error":       files.ErrInvalidPath,
	"an unknown root error":       files.ErrUnknownRoot,
	"a read only root error":      files.ErrReadOnly,
	"a path not found error":      files.ErrNotFound,
	"an already exists error":     files.ErrExists,
	"a not a regular file error":  files.ErrNotRegular,
	"a too large error":           files.ErrTooLarge,
	"a too many entries error":    files.ErrTooMany,
	"an invalid grant error":      files.ErrGrant,
	"a dialog already open error": files.ErrBusy,
	"a dialog unavailable error":  files.ErrDialog,
	"a filesystem error":          files.ErrIO,

	"a rejected request error":        sshtunnel.ErrInvalidRequest,
	"a too many tunnels error":        sshtunnel.ErrTooMany,
	"an unknown tunnel error":         sshtunnel.ErrNotFound,
	"a connection error":              sshtunnel.ErrConnect,
	"a handshake error":               sshtunnel.ErrHandshake,
	"an authentication error":         sshtunnel.ErrAuth,
	"a changed host key error":        sshtunnel.ErrHostKeyChanged,
	"a host key store error":          sshtunnel.ErrHostKeyStore,
	"a private key error":             sshtunnel.ErrKey,
	"a key grant error":               sshtunnel.ErrGrant,
	"a destination unreachable error": sshtunnel.ErrForward,
	"a timeout error":                 sshtunnel.ErrTimeout,
	"a shut down tunnels error":       sshtunnel.ErrClosed,

	"a credits not found error":   credits.ErrNotFound,
	"a credits unavailable error": credits.ErrUnavailable,
	"a database busy error":       credits.ErrBusy,
	"a credits too large error":   credits.ErrTooLarge,
	"a shut down credits error":   credits.ErrClosed,
	"a deadline exceeded error":   context.DeadlineExceeded,

	"a cql invalid request error":     cqlai.ErrInvalidRequest,
	"a cql unsupported option error":  cqlai.ErrUnsupported,
	"a cql too many sessions error":   cqlai.ErrTooMany,
	"a cql unknown session error":     cqlai.ErrNotFound,
	"a cql busy error":                cqlai.ErrBusy,
	"a cql connect error":             cqlai.ErrConnect,
	"a cql authentication error":      cqlai.ErrAuth,
	"a cql tls error":                 cqlai.ErrTLS,
	"a cql credentials error":         cqlai.ErrCredentials,
	"a cql tunnel error":              cqlai.ErrTunnel,
	"a cql grant error":               cqlai.ErrGrant,
	"a cql ambient credentials error": cqlai.ErrAmbientConfig,
	"a cql request failed error":      cqlai.ErrExecute,
	"a cql result too large error":    cqlai.ErrResultTooLarge,
	"a cql timeout error":             cqlai.ErrTimeout,
	"a cql canceled error":            cqlai.ErrCanceled,
	"a cql no trace error":            cqlai.ErrNoTrace,
	"a cql shut down error":           cqlai.ErrClosed,
	"a cql ai not configured error":   cqlai.ErrAINotConfigured,
	"a cql ai provider error":         cqlai.ErrAIProvider,

	"a rejected local cluster request error": docker.ErrInvalidRequest,
	"an unknown local cluster error":         docker.ErrNotFound,
	"a local cluster busy error":             docker.ErrBusy,
	"a running local cluster error":          docker.ErrRunning,
	"a too many local clusters error":        docker.ErrTooMany,
	"a missing containers tool error":        docker.ErrNotInstalled,
	"a containers tool run error":            docker.ErrRun,
	"a local cluster timeout error":          docker.ErrTimeout,
	"a local cluster storage error":          docker.ErrStorage,
	"a shut down local clusters error":       docker.ErrClosed,

	"a transform invalid input error": transform.ErrInvalidInput,
	"a transform too large error":     transform.ErrTooLarge,
	"a transform not found error":     transform.ErrNotFound,
	"a transform grant error":         transform.ErrGrant,
	"a transform crypto error":        transform.ErrCrypto,
	"a transform file error":          transform.ErrIO,
	"a transform unavailable error":   transform.ErrUnavailable,
	"a transform timeout error":       transform.ErrTimeout,
	"a shut down transform error":     transform.ErrClosed,
}

func (w *world) theOperationFailsWith(kind string) error {
	want, ok := failureKinds[kind]
	if !ok {
		return fmt.Errorf("unknown failure kind %q", kind)
	}
	if err := w.theOperationFails(); err != nil {
		return err
	}
	if !errors.Is(w.err, want) {
		return fmt.Errorf("expected %s (%v), got: %v", kind, want, w.err)
	}
	return nil
}

func lines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func registerShared(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^an empty workbench folder$`, w.anEmptyWorkbenchFolder)
	sc.Step(`^the operation succeeds$`, w.theOperationSucceeds)
	sc.Step(`^the operation fails$`, w.theOperationFails)
	sc.Step(`^the operation fails with (an? [a-z ]+ error)$`, w.theOperationFailsWith)
}
