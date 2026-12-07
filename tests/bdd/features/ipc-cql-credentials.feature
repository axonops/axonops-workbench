# A connection saved without its credentials is asked for them when it is
# tested or opened. The person types them in the prompt and they travel in the
# payload of that one pty:test-connection or pty:create call: used for it,
# never kept, never saved unless the person saved them with the connection,
# and never part of an answer.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: Credentials typed in the connect prompt
  As a workbench user
  I want to type the credentials a connection does not keep
  So that I can connect without them being stored or leaked

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","credentials":{"auth":true}}}}

  Scenario: The typed credentials open the session
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "typed-user-41" and the password "Typed-Pw-90210!"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "Typed-Pw-90210!"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "typed-user-41"

  Scenario: The typed credentials test a saved connection
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster saw the username "typed-user-41" and the password "Typed-Pw-90210!"
    And the reply on "pty:test-connection:req1" does not contain "Typed-Pw-90210!"

  Scenario: A wrong typed password is a fixed text that repeats nothing typed
    Given the cluster refuses sessions with an authentication error mentioning "typed-user-41 Typed-Pw-90210!"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "authentication failed [auth]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "Typed-Pw-90210!"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "typed-user-41"

  Scenario: The credentials are used once and not kept
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the cluster saw the username "" and the password ""

  Scenario: The credentials are not saved with the connection
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the listed connection "Production" has no secrets
    And no file in the workbench folder contains "Typed-Pw-90210!"
    And no file in the workbench folder contains "typed-user-41"

  Scenario Outline: A set of credentials that is not text of a sane size is refused before the cluster is tried
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":<credentials>}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "the connection settings are not valid [invalid]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "typed-user-41"
    And the cluster saw no connection attempt

    Examples:
      | credentials                                                |
      | {"username":"typed-user-41","token":"x"}                   |
      | {"username":"typed-user-41","password":5}                  |
      | {"username":"typed-user-41","password":"a\u0000b"}         |
      | "typed-user-41"                                            |

  Scenario: The intro window cannot open a session with credentials
    When the intro window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"typed-user-41","password":"Typed-Pw-90210!"}}
    Then the call is refused for this window
    And the cluster saw no connection attempt
