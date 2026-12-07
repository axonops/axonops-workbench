# The Add connection dialog tests a connection, and a saved connection is
# opened to run statements, through the pty:* channels. The main process
# answers on the reply channels the page listens on; whatever goes wrong is an
# answer with a fixed text, so the dialog is never left waiting, and no answer
# holds a host, a user name, a password or the driver's own text.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: Testing and opening connections through the pty channels
  As a workbench user
  I want to test a connection before saving it and then run a query on it
  So that I know the cluster is reachable and my credentials are not leaked

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections

  Scenario: A passing test answers with the version and the data centers
    Given the cluster runs Cassandra version "4.1.3"
    And the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"username":"cass-admin-7","password":"Zq9!hunter-two"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the reply on "pty:test-connection:req1" has "version" equal to "4.1.3"
    And the reply on "pty:test-connection:req1" has "datacenter" equal to "dc1"
    And the reply on "pty:test-connection:req1" has "datacenters.1.datacenter" equal to "dc2"
    And the reply on "pty:test-connection:req1" has "requestID" equal to "req1"
    And the reply on "pty:test-connection:req1" has no "terminated"
    And the reply on "pty:test-connection:req1" does not contain "Zq9!hunter-two"
    And the cluster saw the username "cass-admin-7" and the password "Zq9!hunter-two"
    And 0 sessions are open at the cluster through the pty channels

  Scenario Outline: A failing test answers with a fixed text that names neither the host nor the credentials
    Given the cluster refuses sessions with an <kind> error mentioning "db-secret.internal 10.9.9.9 Zq9!hunter-two cass-admin-7"
    And the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db-secret.internal","port":9042,"username":"cass-admin-7","password":"Zq9!hunter-two"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" has "error" equal to "<text>"
    And the reply on "pty:test-connection:req1" has no "terminated"
    And the reply on "pty:test-connection:req1" does not contain "db-secret"
    And the reply on "pty:test-connection:req1" does not contain "10.9.9.9"
    And the reply on "pty:test-connection:req1" does not contain "Zq9!hunter-two"
    And the reply on "pty:test-connection:req1" does not contain "cass-admin-7"

    Examples:
      | kind           | text                                                |
      | authentication | authentication failed [auth]                        |
      | connect        | the node could not be reached [connect]             |
      | TLS            | the TLS settings could not be used or verified [tls] |

  Scenario Outline: A test with invalid settings is answered and never reaches the cluster
    Given the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" with the payload <payload>
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" has "error" equal to "the connection settings are not valid [invalid]"
    And the cluster saw no connection attempt

    Examples:
      | payload                                                                                                |
      | {"requestID":"req1","processID":"proc1","host":"db.example.com","port":70000}                           |
      | {"requestID":"req1","processID":"proc1","host":"db.example.com","port":-1}                              |
      | {"requestID":"req1","processID":"proc1","host":"bad host!;drop","port":9042}                            |
      | {"requestID":"req1","processID":"proc1","host":"","port":9042}                                          |
      | {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"unexpected":true}          |
      | {"requestID":"req1","processID":"proc1","host":7,"port":9042}                                           |
      | {"requestID":"req1","processID":"not a valid id","host":"db.example.com","port":9042}                   |
      | {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"ssl":{"enabled":true}}     |

  Scenario Outline: A test whose answer channel cannot be named is refused
    Given the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" with the payload <payload>
    Then the call is refused as an invalid payload
    And the cluster saw no connection attempt

    Examples:
      | payload                                                                   |
      | {"requestID":"a:b","processID":"proc1","host":"db.example.com","port":9042} |
      | {"requestID":"a*","processID":"proc1","host":"db.example.com","port":9042}  |
      | {"requestID":"","processID":"proc1","host":"db.example.com","port":9042}    |
      | {"processID":"proc1","host":"db.example.com","port":9042}                   |
      | null                                                                       |
      | "text"                                                                     |

  Scenario: Vault credentials are refused when this build has no Vault client
    Given the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"https://vault.example.com:8200"},"credentials":{"vaultToken":"t"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "this option is not supported [unsupported]"
    And the cluster saw no connection attempt

  Scenario: A test that is stopped answers as terminated
    Given the cluster holds new connections until they are released
    And the ipc layer serves the cql channels over that cluster
    When the main window sends "pty:test-connection" in the background with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042}
    And the main window sends "pty:test-connection:terminate" with the payload "proc1"
    Then the background call answers on "pty:test-connection:req1" with "terminated" equal to true
    And the cluster saw no connection attempt that succeeded

  Scenario: The intro window cannot test or open connections
    Given the ipc layer serves the cql channels over that cluster
    When the intro window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042}
    Then the call is refused for this window
    When the intro window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the call is refused for this window
    When the intro window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"select 1"}
    Then the call is refused for this window
    And the cluster saw no connection attempt

  Scenario: A saved connection is opened with its decrypted credentials and runs a paged query
    Given the cluster runs Cassandra version "4.1.3"
    And the statement "select * from shop.items" returns 150 rows
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the reply on "pty:connection-status:connection-aaaa111111" has "version" equal to "4.1.3"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "Zq9!hunter-two"
    And the cluster saw the username "cass-admin-7" and the password "Zq9!hunter-two"
    And 1 session is open at the cluster through the pty channels
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"select * from shop.items","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "SELECT"
    And the reply on "pty:data:connection-aaaa111111" has "output.data.rows.0.name" equal to "row-0"
    And the reply on "pty:data:connection-aaaa111111" has "output.data.hasMore" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.allCompleted" equal to false
    And the reply on "pty:data:connection-aaaa111111" has "blockID" equal to "blk1"
    When the main window fetches the next page of "connection-aaaa111111" for the block "blk1" and the sub-output "sub1"
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.hasMore" equal to false
    And the reply on "pty:data:connection-aaaa111111" has "fromNextPage" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "subOutputID" equal to "sub1"
    When the main window sends "pty:close" with the payload "connection-aaaa111111"
    Then 0 sessions are open at the cluster through the pty channels
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"select * from shop.items","blockID":"blk2"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "no such session [session]"

  Scenario: A statement the server refuses is shown as it is, and other failures as fixed texts
    Given the statement "drop table shop.items" is refused with code 8704 and the message "unauthorized"
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"drop table shop.items","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to false
    And the reply on "pty:data:connection-aaaa111111" has "output.code" equal to 8704
    And the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "unauthorized"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"   ","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "the connection settings are not valid [invalid]"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"/tmp/x.cql","blockID":"blk1","isSourceCommand":true}
    Then the reply on "cql:file:execute:data:connection-aaaa111111" has "output.success" equal to false
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"quit"}
    Then the call has no replies

  Scenario Outline: A command or a fetch with an invalid payload is refused
    Given the ipc layer serves the cql channels over that cluster
    When the main window sends "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | channel              | payload                                                                      |
      | pty:command          | {"id":"a:b","cmd":"select 1"}                                                  |
      | pty:command          | {"id":"connection-aaaa111111","cmd":"select 1","blockID":"a b"}               |
      | pty:fetch-next-query | {"id":"connection-aaaa111111","queryID":"","blockID":"b","subOutputID":"s"}   |
      | pty:close            | "a:b"                                                                          |
      | pty:set-paging       | {"id":"connection-aaaa111111","value":0}                                       |
      | pty:set-paging       | {"id":"connection-aaaa111111","value":100000}                                  |
      | ssh-tunnel:close     | {"id":"connection-aaaa111111"}                                                 |
      | ssh-tunnel:close     | "a:b"                                                                          |
      | ssh-tunnel:close     | 42                                                                             |

  Scenario: A saved connection that is not there is answered on the status channel
    Given the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    When the main window sends "pty:create" with the payload {"id":"connection-zzzz999999","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-zzzz999999" has "connected" equal to false
    And the reply on "pty:connection-status:connection-zzzz999999" has "error" equal to "the saved connection was not found [not-found]"
    And the cluster saw no connection attempt

  Scenario: The connection card tests a saved connection by its ID, with the host and credentials read in Go
    Given the cluster runs Cassandra version "4.1.3"
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the reply on "pty:test-connection:req1" has "version" equal to "4.1.3"
    And the reply on "pty:test-connection:req1" does not contain "Zq9!hunter-two"
    And the reply on "pty:test-connection:req1" does not contain "db-secret"
    And the cluster saw the username "cass-admin-7" and the password "Zq9!hunter-two"
    And 0 sessions are open at the cluster through the pty channels

  Scenario: The card's test of a saved connection that is not there is answered with a fixed text
    Given the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-zzzz999999"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" has "error" equal to "the saved connection was not found [not-found]"
    And the cluster saw no connection attempt

  Scenario: Closing the tunnel of a connection that has none is quiet, and the intro window cannot do it
    Given the ipc layer serves the cql channels over that cluster
    When the main window sends "ssh-tunnel:close" with the payload "connection-aaaa111111"
    Then the call has no replies
    When the intro window sends "ssh-tunnel:close" with the payload "connection-aaaa111111"
    Then the call is refused for this window
