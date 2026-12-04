# Running a file of CQL statements (SOURCE) and reading a query trace are not
# possible with what cqlai makes public: its statement splitter and file runner
# are internal, and a trace can only be read for the last traced statement,
# without Cassandra's trace session ID. The page is still answered on every
# channel it waits on, with a fixed text and never with the file's path, so no
# work area is left busy. The stop button of a file run stops the statement the
# session is running.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: File runs, their stop button and query traces behind the pty channels
  As a workbench user
  I want to be told plainly what this build cannot do
  So that the work area is released and nothing from my machine is echoed

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}

  Scenario: A file run is refused as complete on the file channel and the path is not repeated
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"/home/someone/private/seed.cql","blockID":"blk1","isSourceCommand":true,"stopOnError":true}
    Then the reply on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And the reply on "cql:file:execute:data:connection-aaaa111111" has "output.cancelled" equal to false
    And the reply on "cql:file:execute:data:connection-aaaa111111" has "output.success" equal to false
    And the reply on "cql:file:execute:data:connection-aaaa111111" has "output.errors.0" equal to "running a file of CQL statements is not available in this build"
    And the reply on "cql:file:execute:data:connection-aaaa111111" has "blockID" equal to "blk1"
    And the reply on "cql:file:execute:data:connection-aaaa111111" does not contain "someone"
    And the reply on "cql:file:execute:data:connection-aaaa111111" does not contain "seed.cql"
    And the cluster saw no statement mentioning "seed.cql"

  Scenario: The stop button of a file run is always answered
    When the main window sends "pty:stop-source-execution" with the payload "connection-aaaa111111"
    Then the reply on "pty:stop-source-execution:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:stop-source-execution:connection-aaaa111111" has "output.cancelled" equal to false

  Scenario: Stopping a session that does not exist is answered the same way
    When the main window sends "pty:stop-source-execution" with the payload "connection-nothing"
    Then the reply on "pty:stop-source-execution:connection-nothing" has "output.success" equal to true
    And the reply on "pty:stop-source-execution:connection-nothing" has "output.cancelled" equal to false

  Scenario: A query trace is refused with no result
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"e5a0b6d0-0000-11ef-8000-000000000001"}
    Then the reply on "connection:query-tracing:req9" is empty
    And the cluster saw no statement mentioning "system_traces"

  Scenario Outline: A request that is not an ID of the right shape is refused
    When the main window sends "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | channel                   | payload                                                              |
      | pty:stop-source-execution | "a:b"                                                                |
      | pty:stop-source-execution | {"id":"connection-aaaa111111"}                                       |
      | pty:query-tracing         | {"id":"r","connectionID":"connection-aaaa111111","sessionID":"x y"}  |
      | pty:query-tracing         | {"id":"r:1","connectionID":"connection-aaaa111111","sessionID":"ab"} |
      | pty:query-tracing         | {"id":"r","connectionID":"connection-aaaa111111"}                    |

  Scenario Outline: The intro window cannot use them
    When the intro window sends "<channel>" with the payload <payload>
    Then the call is refused for this window

    Examples:
      | channel                   | payload                                                        |
      | pty:stop-source-execution | "connection-aaaa111111"                                        |
      | pty:query-tracing         | {"id":"r","connectionID":"connection-aaaa111111","sessionID":"ab"} |
