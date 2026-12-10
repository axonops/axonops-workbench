# A person can ask for Touch ID before the saved credentials of a connection
# are used. The switch is off until the person turns it on, turning it on or
# off needs a passed check, and with it on a test or a session of a saved
# connection that keeps credentials shows the prompt once and goes on only
# when it passes. The system prompt is a stand-in that answers as each
# scenario says.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster and keychains, removed in the After hook. Scenarios are
# parallel-safe.
Feature: Touch ID before saved credentials are used
  As a workbench user
  I want my saved connection credentials to need Touch ID
  So that someone at my unlocked machine cannot open my clusters

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}

  Scenario: The check is off by default and a session opens without a prompt
    When the main window invokes "settings:biometric:get"
    Then the returned value is {"available":true,"enabled":false}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the Touch ID prompt was shown 0 times

  Scenario: Turning the check on needs a passed prompt
    Given the person answers the Touch ID prompt with "pass"
    When the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    Then the returned value is {"available":true,"enabled":true,"ok":true}
    And the Touch ID prompt was shown 1 time

  Scenario Outline: A prompt that does not pass leaves the check off
    Given the person answers the Touch ID prompt with "<answer>"
    When the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    Then the returned value is {"available":true,"enabled":false,"ok":false,"reason":"<reason>"}
    When the main window invokes "settings:biometric:get"
    Then the returned value is {"available":true,"enabled":false}

    Examples:
      | answer | reason   |
      | cancel | canceled |
      | fail   | failed   |

  Scenario: With the check on, a passed prompt opens the session with the saved credentials
    Given the person answers the Touch ID prompt with "pass"
    And the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "cass-admin-7" and the password "Zq9!hunter-two"
    And the Touch ID prompt was shown 2 times

  Scenario Outline: With the check on, a prompt that does not pass opens nothing and reveals nothing
    Given the person answers the Touch ID prompt with "pass"
    And the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    And the person answers the Touch ID prompt with "<answer>"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "the saved credentials were not unlocked [locked]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "Zq9!hunter-two"
    And the cluster saw no connection attempt

    Examples:
      | answer |
      | cancel |
      | fail   |

  Scenario: With the check on, a test of the saved connection that is not unlocked reaches no node
    Given the person answers the Touch ID prompt with "pass"
    And the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    And the person answers the Touch ID prompt with "cancel"
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" does not contain "Zq9!hunter-two"
    And the cluster saw no connection attempt

  Scenario: Turning the check off needs a passed prompt too
    Given the person answers the Touch ID prompt with "pass"
    And the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    And the person answers the Touch ID prompt with "cancel"
    When the main window invokes "settings:biometric:set" with the payload {"enabled":false}
    Then the returned value is {"available":true,"enabled":true,"ok":false,"reason":"canceled"}

  Scenario: A machine without Touch ID reports it unavailable and cannot turn it on
    Given Touch ID is not available on this machine
    When the main window invokes "settings:biometric:get"
    Then the returned value is {"available":false,"enabled":false}
    When the main window invokes "settings:biometric:set" with the payload {"enabled":true}
    Then the returned value is {"available":false,"enabled":false,"ok":false,"reason":"unavailable"}
    And the Touch ID prompt was shown 0 times

  Scenario: The intro window cannot change the setting
    When the intro window invokes "settings:biometric:set" with the payload {"enabled":false}
    Then the call is refused for this window
