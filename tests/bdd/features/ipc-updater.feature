# The renderer used to ask the GitHub releases API from the page. The page's
# policy only lets it connect to the app itself, so the main process asks, at
# one fixed address, and answers whether a newer release exists. The page
# sends its own version and nothing else, and learns three values.
#
# Isolation: each scenario starts its own local release server; nothing
# reaches the real GitHub API. Scenarios are parallel-safe.
Feature: Checking for a newer release from the main process
  As a workbench user
  I want to be told when a newer release exists
  So that I can update, without the page being able to reach other hosts

  Scenario: A newer release is reported with its page
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call succeeds
    And the update answer is available with version "1.3.0"
    And the update link is the project's release page for "v1.3.0"

  Scenario Outline: No update is reported when the release is not newer
    Given a release server whose latest release is "<latest>"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"<current>"}
    Then the call succeeds
    And the update answer is not available

    Examples:
      | latest | current     |
      | v1.2.0 | 1.2.0       |
      | v1.2.0 | 1.3.0       |
      | v1.2.0 | 1.2.0+build |
      | v1.2.0-rc.1 | 1.2.0  |

  Scenario: The link in the release document is not trusted
    Given a release server whose latest release is "v2.0.0" with the link "https://evil.example/download"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.0.0"}
    Then the call succeeds
    And the update link is the project's release page for "v2.0.0"

  Scenario: Release notes arrive as plain text and asset links are built by the shell
    Given a release server whose latest release is "v2.0.0" with the notes "* Fix <img src=x onerror=y>a [link](javascript:alert(1)) bug" and the assets "AxonOps.Workbench-2.0.0-linux-amd64.deb,../../evil,AxonOps.Workbench-2.0.0-mac-arm64.dmg"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.0.0"}
    Then the call succeeds
    And the update notes are "* Fix a link bug"
    And the update assets are "AxonOps.Workbench-2.0.0-linux-amd64.deb,AxonOps.Workbench-2.0.0-mac-arm64.dmg"

  Scenario: Very long release notes are cut to 16 KiB
    Given a release server whose latest release is "v2.0.0" with very long notes
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.0.0"}
    Then the call succeeds
    And the update notes are at most 16384 bytes

  Scenario Outline: Only the main window can ask
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server
    When the <window> window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call is refused for this window
    And the release server was not asked

    Examples:
      | window    |
      | intro     |
      | webview-1 |
      | unknown   |

  Scenario Outline: A page cannot choose anything but its version
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload <payload>
    Then the call is refused as an invalid payload
    And the release server was not asked

    Examples:
      | payload                                                 |
      | {"version":"1.2.0","url":"https://evil.example/"}       |
      | {"version":"1.2.0","endpoint":"http://127.0.0.1:1/"}    |
      | {"version":1}                                           |
      | ["1.2.0"]                                               |

  Scenario Outline: A version that is not a semantic version never leaves the app
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"<version>"}
    Then the call fails with the error "updater: invalid version"
    And the release server was not asked

    Examples:
      | version        |
      |                |
      | latest         |
      | 1.2            |
      | 1.2.3.4        |
      | ../../etc      |
      | 01.2.3         |

  Scenario: A payload over the cap is refused
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with a payload of 4096 bytes
    Then the call is refused as too large
    And the release server was not asked

  Scenario Outline: A failing release server is reported without its details
    Given a release server that answers <status> with the text "secret-detail-from-server"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call fails with the error "<error>"
    And the error does not mention the server's address or text

    Examples:
      | status | error                |
      | 500    | updater: unavailable |
      | 404    | updater: unavailable |
      | 429    | updater: rate limited |

  Scenario: A release server that redirects to another host is refused
    Given a release server that redirects to another host
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call fails with the error "updater: redirect refused"
    And the other host was not contacted

  Scenario: An answer that is not a release is refused
    Given a release server that answers 200 with the text "<html>nope</html>"
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call fails with the error "updater: unexpected response"

  Scenario: An oversized answer is refused
    Given a release server that answers with 3 MiB of text
    And the ipc layer checking that release server
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call fails with the error "updater: response too large"

  Scenario: Checks made in quick succession ask the server once
    Given a release server whose latest release is "v1.3.0"
    And the ipc layer checking that release server with a one minute interval
    When the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    And the main window invokes "updater:check" with the payload {"version":"1.2.0"}
    Then the call succeeds
    And the release server was asked 1 time
    When the main window invokes "updater:check" with the payload {"version":"1.2.1"}
    Then the call fails with the error "updater: rate limited"
    And the release server was asked 1 time
