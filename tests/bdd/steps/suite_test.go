//go:build bdd

package bdd_test

import (
	"testing"

	"github.com/cucumber/godog"
)

func InitializeScenario(sc *godog.ScenarioContext) {
	w := &world{}
	sc.Before(w.before)
	sc.After(w.after)
	registerShared(sc, w)
	registerConfig(sc, w)
	registerConfigUpgrade(sc, w)
	registerLogging(sc, w)
	registerCrypto(sc, w)
	registerKeychain(sc, w)
	registerFiles(sc, w)
	registerSSHTunnel(sc, w)
	registerCredits(sc, w)
	registerCQL(sc, w)
	registerDocker(sc, w)
	registerTransform(sc, w)
	registerIPC(sc, w)
	registerSecondLaunch(sc, w)
	registerIPCWorkspaces(sc, w)
	registerIPCWorkspacesCustom(sc, w)
	registerIPCConnections(sc, w)
	registerIPCCQL(sc, w)
	registerCQLTransfer(sc, w)
	registerVault(sc, w)
	registerCQLObjects(sc, w)
	registerIPCCQLLegacy(sc, w)
	registerIPCMenu(sc, w)
	registerIPCDocker(sc, w)
	registerIPCDialogs(sc, w)
	registerIPCUserFiles(sc, w)
	registerIPCStaged(sc, w)
	registerIPCTransform(sc, w)
	registerIPCWindow(sc, w)
	registerIPCWebview(sc, w)
	registerSSHTunnelLabels(sc, w)
	registerIPCSSHTunnel(sc, w)
	registerIPCUpdater(sc, w)
	registerIPCToolPaths(sc, w)
	registerIPCAISettings(sc, w)
	registerIPCBiometric(sc, w)
	registerCQLAI(sc, w)
	registerIPCScripts(sc, w)
	registerHTTPClient(sc, w)
}

func TestFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: InitializeScenario,
		Options: &godog.Options{
			Format:   "pretty",
			Paths:    []string{"../features"},
			Strict:   true, // undefined or pending steps must fail the run
			TestingT: t,
		},
	}
	if suite.Run() != 0 {
		t.Fatal("godog scenarios failed; see the report above")
	}
}
