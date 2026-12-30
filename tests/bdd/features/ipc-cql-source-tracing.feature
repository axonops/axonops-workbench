# Without the transfer service (a layer built with no COPY and file runs, see
# ipc-cql-file-run.feature for the one that has it) running a file of CQL
# statements is refused. The page is still answered on every channel it waits
# on, with a fixed text and never with the file's path, so no work area is left
# busy. The stop button stops the statement the session is running. The trace
# button of a traced statement reads its trace session from the cluster.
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

  Scenario: The trace button of a traced statement gets the events of its trace session
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"8F1A6B40-0000-11EF-8000-0242AC110002"}
    Then the reply on "connection:query-tracing:req9" has "result.success" equal to true
    And the reply on "connection:query-tracing:req9" has "connectionID" equal to "connection-aaaa111111"
    And the reply on "connection:query-tracing:req9" has "result.data.session.sessionId" equal to "8f1a6b40-0000-11ef-8000-0242ac110002"
    And the reply on "connection:query-tracing:req9" has 3 entries at "result.data.events"
    And the reply on "connection:query-tracing:req9" has "result.data.events.0.activity" equal to "Parsing statement"
    And the reply on "connection:query-tracing:req9" has "result.data.events.2.source_elapsed" equal to 310
    And the reply on "connection:query-tracing:req9" has "result.data.events.0.source" equal to "10.0.0.1"
    And the reply on "connection:query-tracing:req9" has "result.data.events.0.session_id" equal to "8f1a6b40-0000-11ef-8000-0242ac110002"
    And the reply on "connection:query-tracing:req9" has no "result.data.session.client"

  Scenario: A trace with more events than a reply may carry is cut
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"8f1a6b40-0000-11ef-8000-0242ac110003"}
    Then the reply on "connection:query-tracing:req9" has 1000 entries at "result.data.events"
    And the reply on "connection:query-tracing:req9" has "result.data.complete" equal to true

  Scenario: A trace that is written late is waited for
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"8f1a6b40-0000-11ef-8000-0242ac110005"}
    Then the reply on "connection:query-tracing:req9" has "result.data.complete" equal to true
    And the reply on "connection:query-tracing:req9" has 2 entries at "result.data.events"

  Scenario Outline: A trace that is not complete at the deadline is answered as such
    Given a config file containing:
      """
      [limit]
      traceWaitSeconds=1
      """
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"<session>"}
    Then the reply on "connection:query-tracing:req9" has "result.data.complete" equal to false
    And the reply on "connection:query-tracing:req9" has "result.data.session.sessionId" equal to "<session>"
    And the reply on "connection:query-tracing:req9" has <events> entries at "result.data.events"

    Examples:
      | session                              | events |
      | 8f1a6b40-0000-11ef-8000-0242ac110006 | 1      |
      | 8f1a6b40-0000-11ef-8000-0242ac110009 | 0      |

  Scenario Outline: A trace that cannot be given is the empty answer
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"<session>"}
    Then the reply on "connection:query-tracing:req9" is empty
    And the reply on "connection:query-tracing:req9" does not contain "secret"

    Examples:
      | session                              |
      | 8f1a6b40-0000-11ef-8000-0242ac110004 |

  Scenario Outline: A session ID that is not a UUID never reaches the cluster
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-aaaa111111","sessionID":"<session>"}
    Then the reply on "connection:query-tracing:req9" is empty
    And the cluster was asked for no trace session

    Examples:
      | session                               |
      | ab                                    |
      | x y                                   |
      | 8f1a6b40-0000-11ef-8000-0242ac1100020 |
      | ' OR 1=1                              |

  Scenario: A connection that is not open has no trace
    When the main window sends "pty:query-tracing" with the payload {"id":"req9","connectionID":"connection-nothing","sessionID":"8f1a6b40-0000-11ef-8000-0242ac110002"}
    Then the reply on "connection:query-tracing:req9" is empty
    And the cluster was asked for no trace session

  Scenario Outline: A request that is not an ID of the right shape is refused
    When the main window sends "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | channel                   | payload                                                              |
      | pty:stop-source-execution | "a:b"                                                                |
      | pty:stop-source-execution | {"id":"connection-aaaa111111"}                                       |
      | pty:query-tracing         | {"id":"r:1","connectionID":"connection-aaaa111111","sessionID":"ab"} |
      | pty:query-tracing         | {"id":"r","connectionID":"c:1","sessionID":"ab"}                     |

  Scenario Outline: The intro window cannot use them
    When the intro window sends "<channel>" with the payload <payload>
    Then the call is refused for this window

    Examples:
      | channel                   | payload                                                        |
      | pty:stop-source-execution | "connection-aaaa111111"                                        |
      | pty:query-tracing         | {"id":"r","connectionID":"connection-aaaa111111","sessionID":"ab"} |
