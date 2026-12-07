# The connection options of a saved cqlsh.rc that a session can honour are
# applied when the connection is opened or tested: connect_timeout and
# request_timeout of [connection], in seconds. Options this build does not
# apply (the [ui], [csv], [cql], [tracing], [certfiles], [preconnect] and
# [postconnect] sections and the rest of [connection]) never fail a connection
# and never appear in an answer.
#
# Isolation: each scenario works in its own temporary workbench folder with its
# own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: Timeouts and ignored options of a saved cqlsh.rc
  As a workbench user who upgraded
  I want the timeouts of my saved connections to keep their effect
  So that slow clusters still connect and unknown options do not break anything

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: The timeouts of the cqlsh.rc are given to the session
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Slow","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\nconnect_timeout = 7\nrequest_timeout = 40\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was given the connect timeout 7 seconds and the request timeout 40 seconds

  Scenario: The test of a saved connection uses them too
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Slow","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\nconnect_timeout = 9\nrequest_timeout = 25\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster was given the connect timeout 9 seconds and the request timeout 25 seconds

  Scenario: A timeout that is not a usable number leaves the default
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Odd","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\nconnect_timeout = soon\nrequest_timeout = -3\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was given the connect timeout 30 seconds and the request timeout 120 seconds

  Scenario: Options this build does not apply do not stop the connection
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Rich","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n\n[ui]\nfloat_precision = 5\n\n[cql]\nversion = 3.4.0\n\n[certfiles]\nglobal = /nowhere/ca.pem\n\n[preconnect]\nrun = /bin/true\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "nowhere"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "preconnect"
