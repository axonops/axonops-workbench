# Starting a cluster runs "compose up -d" for the project and stopping it runs
# "compose down". The containers tool is run directly, with arguments only
# and never through a shell, in the folder of the project. A command that ran
# and failed is a result carrying its output; an error is for a tool that is
# missing, cannot run, takes too long or is cancelled.
#
# Waits: a start that is still running is observed by waiting (bounded to 10
# seconds) for the stand-in tool to be entered, never by sleeping.
# Isolation: no real containers tool is run.
Feature: Starting and stopping local clusters
  As a workbench user
  I want to start and stop a local cluster
  So that its containers only run while I use them

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed
    And a saved local cluster "abc12"

  Scenario: Starting a cluster brings its project up
    Given the containers tool prints "Container cassandra-0 Started" and exits with status 0
    When I start local cluster "abc12"
    Then the operation succeeds
    And the result is a success showing "Container cassandra-0 Started"
    And the containers tool was asked to bring up the project of "abc12"
    And the containers tool was run in the folder of "abc12"
    And no command line went through a shell

  Scenario: Stopping a cluster takes its project down
    When I stop local cluster "abc12"
    Then the operation succeeds
    And the result is a success
    And the containers tool was asked to take down the project of "abc12"

  Scenario: A start that fails shows why
    Given the containers tool prints "pull access denied for the image" and exits with status 1
    When I start local cluster "abc12"
    Then the operation succeeds
    And the result is a failure showing "pull access denied for the image"

  Scenario: A stop that fails shows why
    Given the containers tool prints "cannot connect to the daemon" and exits with status 1
    When I stop local cluster "abc12"
    Then the result is a failure showing "cannot connect to the daemon"

  Scenario: A start that finds the project already in use counts as started
    Given the containers tool prints "Bind for 0.0.0.0:9042 failed: port is already in use" and exits with status 1
    When I start local cluster "abc12"
    Then the result is a success showing "is already in use"

  Scenario: Output is cleaned of escape sequences
    Given the containers tool prints colored output ending with "THE-END" and exits with status 0
    When I start local cluster "abc12"
    Then the result is a success showing "THE-END"
    And the output holds no escape sequence

  Scenario: A cluster that is not saved cannot be started
    When I start local cluster "zzz99"
    Then the operation fails with an unknown local cluster error
    And the containers tool was never run

  Scenario: Podman is used when it is the selected tool
    Given the selected containers tool is podman
    When I start local cluster "abc12"
    Then the operation succeeds
    And the containers tool that ran was podman

  Scenario: A missing containers tool is reported
    Given the containers tool is not installed
    When I start local cluster "abc12"
    Then the operation fails with a missing containers tool error

  Scenario: A containers tool that cannot be started is reported without details
    Given the containers tool cannot be started
    When I start local cluster "abc12"
    Then the operation fails with a containers tool run error
    And the error text names no path

  Scenario: A start that takes too long is ended
    Given the containers tool never finishes unless it is cancelled
    And a start may take at most 50 milliseconds
    When I start local cluster "abc12"
    Then the operation fails with a local cluster timeout error
    And the containers tool process was cancelled

  Scenario: A start can be cancelled
    Given the containers tool never finishes unless it is cancelled
    And a start of local cluster "abc12" is in progress
    When I cancel the operation on local cluster "abc12"
    Then the cancel found an operation
    And the start that was in progress ends with a cancelled error
    And the containers tool process was cancelled

  Scenario: Cancelling when nothing runs finds nothing
    When I cancel the operation on local cluster "abc12"
    Then the cancel found no operation

  Scenario: A second start of the same cluster is refused
    Given the containers tool never finishes unless it is cancelled
    And a start of local cluster "abc12" is in progress
    When I start local cluster "abc12"
    Then the operation fails with a local cluster busy error

  Scenario: A cluster cannot be deleted while it starts
    Given the containers tool never finishes unless it is cancelled
    And a start of local cluster "abc12" is in progress
    When I delete local cluster "abc12"
    Then the operation fails with a local cluster busy error
    And the folder of "abc12" still exists

  Scenario: A stop takes over a start that is still running
    Given the containers tool never finishes unless it is cancelled
    And a start of local cluster "abc12" is in progress
    When I stop local cluster "abc12"
    Then the operation succeeds
    And the start that was in progress ends with a cancelled error
    And the containers tool was asked to take down the project of "abc12"

  Scenario: Only a limited number of starts run at once
    Given the containers tool never finishes unless it is cancelled
    And a saved local cluster "def34"
    And at most 1 project operation may run at once
    And a start of local cluster "abc12" is in progress
    When I start local cluster "def34"
    Then the operation fails with a local cluster busy error

  Scenario: A stop is not refused because the limit is reached
    Given the containers tool never finishes unless it is cancelled
    And a saved local cluster "def34"
    And at most 1 project operation may run at once
    And a start of local cluster "abc12" is in progress
    When I stop local cluster "def34"
    Then the operation succeeds
    And the containers tool was asked to take down the project of "def34"

  Scenario: A cancelled request stops a start
    Given the containers tool never finishes unless it is cancelled
    When I start local cluster "abc12" and the request is cancelled while it runs
    Then the operation fails with a cancelled error
    And the containers tool process was cancelled

  Scenario: An old compose file is migrated on start and a backup is kept
    Given a saved local cluster "old11" with a compose file from an older version
    When I start local cluster "old11"
    Then the operation succeeds
    And the compose file of "old11" sets the AxonOps server through an environment variable
    And the compose file of "old11" no longer has the sed command
    And the compose file of "old11" still defines the service that followed
    And a backup of the original compose file of "old11" was kept
