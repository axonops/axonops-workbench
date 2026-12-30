# Electron showed the AxonOps tab of a connection and the AxonOps view of a
# local cluster in <webview> tags. The Go build shows them in sandboxed frames
# and can open either in a window of its own through webview:open. The page
# sends an address; Go decides. Only the AxonOps SaaS server, the servers saved in a
# connection's AxonOps integration (over the scheme they were saved with), and the AxonOps port
# that the compose file of a saved local cluster publishes on the loopback
# address may be shown. A refusal says nothing about the address. A window that shows a remote page can call no channel at all.
#
# Isolation: the windows are a stand-in that records what it was asked to show
# and opens nothing, and each scenario has its own saved servers and ports.
# Scenarios are parallel-safe.
Feature: Web windows behind the IPC layer
  As a workbench user
  I want to open my AxonOps pages in a window
  So that a remote page never gets more of the app than a place to be shown

  Background:
    Given the ipc layer over a recording web window maker
    And the saved AxonOps servers are ["https://axonops.example.org:8443","axonops-saas"]
    And the saved local clusters have the AxonOps port 3000

  Scenario Outline: An address of an allowed server is opened
    When the main window invokes "webview:open" with the payload {"url":"<address>"}
    Then the call succeeds
    And the web window maker opened "<opened>"

    Examples:
      | address                                                       | opened                                                        |
      | https://dash.axonops.cloud/org/cassandra/c1/deeplink/dashboard/cluster | https://dash.axonops.cloud/org/cassandra/c1/deeplink/dashboard/cluster |
      | https://AXONOPS.example.org:8443/x?a=1                        | https://axonops.example.org:8443/x?a=1                        |
      | http://localhost:3000                                         | http://localhost:3000                                         |
      | http://127.0.0.1:3000/                                        | http://127.0.0.1:3000/                                        |

  Scenario Outline: An address that is not an allowed server is refused and no window opens
    When the main window invokes "webview:open" with the payload {"url":"<address>"}
    Then the call is refused as an address that is not allowed
    And the web window maker opened 0 windows

    Examples:
      | address                                      |
      | https://ai.axonops.cloud/chat                |
      | http://dash.axonops.cloud/chat               |
      | https://dash.axonops.cloud.evil.test/          |
      | https://evil.test/https://dash.axonops.cloud/  |
      | https://dash.axonops.cloud@evil.test/          |
      | https://user:pw@dash.axonops.cloud/            |
      | https://dash.axonops.cloud:8443/               |
      | https://dash.axonops.cloud:/                   |
      | https://dash.axonops.cloud./                   |
      | https://dash.axonops.cloud\\\\@evil.test/      |
      | https://dash.axonops.cloud/\\nx                |
      | https://[::1]/                               |
      | https://example.com/                         |
      | https://axonops.example.org:444/             |
      | file:///etc/passwd                           |
      | javascript:alert(1)                          |
      | data:text/html,<script>1</script>            |
      | wails://localhost/renderer/views/index.html  |
      | //dash.axonops.cloud/                          |
      | http://localhost:3001/                       |
      | http://localhost/                            |
      | http://localhost:03000/                      |
      | http://127.0.0.2:3000/                       |
      | http://[::1]:3000/                           |
      | http://localhost.evil.test:3000/             |
      | http://localhost@evil.test:3000/             |
      | https://localhost:3000/                      |
      | http://0.0.0.0:3000/                         |

  Scenario: A refusal says nothing about the address
    When the main window invokes "webview:open" with the payload {"url":"https://secret-host.evil.test/token=abc"}
    Then the call is refused as an address that is not allowed
    And the refusal says nothing about "secret-host"
    And the refusal says nothing about "token"

  Scenario: A server saved over plain http opens over http on its own origin only
    Given the saved AxonOps servers are ["http://plain.example.org"]
    When the main window invokes "webview:open" with the payload {"url":"http://plain.example.org/"}
    Then the call succeeds
    When the main window invokes "webview:open" with the payload {"url":"https://plain.example.org/"}
    Then the call is refused as an address that is not allowed
    When the main window invokes "webview:open" with the payload {"url":"http://plain.example.org:8080/"}
    Then the call is refused as an address that is not allowed

  Scenario: A server saved over https is not opened over http
    When the main window invokes "webview:open" with the payload {"url":"http://axonops.example.org:8443/"}
    Then the call is refused as an address that is not allowed

  Scenario Outline: Anything but an address in the payload is refused
    When the main window invokes "webview:open" with the payload <payload>
    Then the call is refused
    And the web window maker opened 0 windows

    Examples:
      | payload                                                  |
      | {"url":"https://dash.axonops.cloud/","title":"a"}          |
      | {"url":5}                                                |
      | "https://dash.axonops.cloud/"                              |
      | {}                                                       |
      | {"path":"/etc/passwd"}                                   |

  Scenario Outline: Only the main window may ask
    When the <window> window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    Then the call is refused for this window
    And the web window maker opened 0 windows

    Examples:
      | window    |
      | intro     |
      | unknown   |
      | webview-1 |

  Scenario: Windows opened too fast are refused
    When the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    Then the call succeeds
    When the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    Then the call is refused as too many windows
    And the web window maker opened 1 window

  Scenario: At most four windows are open at once
    When the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    And a pause longer than the open interval
    And the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    And a pause longer than the open interval
    And the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    And a pause longer than the open interval
    And the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    And a pause longer than the open interval
    And the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    Then the call is refused as too many windows
    And the web window maker opened 4 windows
    When the first web window is closed
    And a pause longer than the open interval
    And the main window invokes "webview:open" with the payload {"url":"https://dash.axonops.cloud/chat"}
    Then the call succeeds
    And the web window maker opened 5 windows

  Scenario: A window that shows a remote page can call no channel
    Then every registered channel refuses a window that shows a remote page

  Scenario: A server saved in a connection becomes allowed, and one that was not saved does not
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    When the main window invokes "webview:open" with the payload {"url":"https://dash.example.net/org/cassandra/c1"}
    Then the call is refused as an address that is not allowed
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","axonOpsIntegration":{"organization":"acme","clusterName":"prod","url":"https://dash.example.net"}}}}
    Then the call succeeds
    And a pause longer than the open interval
    When the main window invokes "webview:open" with the payload {"url":"https://dash.example.net/acme/cassandra/prod/deeplink/dashboard/cluster"}
    Then the call succeeds
    And the web window maker opened "https://dash.example.net/acme/cassandra/prod/deeplink/dashboard/cluster"
    And a pause longer than the open interval
    When the main window invokes "webview:open" with the payload {"url":"https://other.example.net/"}
    Then the call is refused as an address that is not allowed

  Scenario: The dashboard port of a local cluster is the one in its compose file
    Given an empty workbench folder
    And a saved local cluster "07a18" listed with the AxonOps port 53971 and published on 33787
    When the main window invokes "webview:open" with the payload {"url":"http://localhost:33787"}
    Then the call succeeds
    And the web window maker opened "http://localhost:33787"
    When the main window invokes "webview:open" with the payload {"url":"http://localhost:53971"}
    Then the call is refused as an address that is not allowed
