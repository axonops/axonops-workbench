# The local clusters of the renderer (the sandbox) are handled by the main
# process behind the docker:* channels. The renderer names a project by its
# folder ID and sends no path, command or argument for the containers tool;
# everything runs through the docker service.
#
# Isolation: the containers tool is a stand-in that never starts a process, and
# each scenario works in its own temporary workbench folder. Scenarios are
# parallel-safe.
Feature: Local clusters behind the IPC layer
  As a workbench user
  I want to create, start, stop and delete a local cluster from the app
  So that I can try Apache Cassandra without installing it

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed
    And the ipc layer over the local clusters service

  Scenario: The check says which tool is used and whether the user may use it
    Given the containers tool answers a version request
    When the main window invokes "docker:check"
    Then the returned value is {"tool":"docker","installed":true,"groupOk":true}

  Scenario: A machine without the tool is reported, not failed
    Given the containers tool is not installed
    When the main window invokes "docker:check"
    Then the returned value is {"tool":"docker","installed":false,"groupOk":true}

  Scenario: No clusters are listed as an empty list
    When the main window invokes "docker:projects"
    Then the returned value is []

  Scenario: A created cluster is saved and listed without any path
    When the main window invokes "docker:create" with the payload {"name":"Dev","cassandraVersion":"4.1","nodes":2,"installAxonOps":false}
    Then the call succeeds
    And the returned cluster is "Dev" with 2 nodes for Cassandra version "4.1" and holds no path
    And the project list has 1 local cluster

  Scenario: A cluster can be created with nothing but the defaults
    When the main window invokes "docker:create" with the payload {}
    Then the returned cluster is "" with 3 nodes for Cassandra version "5.0" and holds no path

  Scenario: A cluster with too many nodes is refused and nothing is saved
    When the main window invokes "docker:create" with the payload {"nodes":21}
    Then the call is refused
    And the project list has 0 local clusters
    And no cluster folder was left behind

  Scenario: Starting a cluster brings its project up and returns the output
    Given a saved local cluster "abc12"
    And the containers tool prints "Container cassandra-0 Started" and exits with status 0
    When the main window invokes "docker:start" with the payload {"folder":"abc12"}
    Then the returned value is {"ok":true,"output":"Container cassandra-0 Started","truncated":false}
    And the containers tool was asked to bring up the project of "abc12"
    And no command line went through a shell

  Scenario: A start that fails is a result with the reason, not an error
    Given a saved local cluster "abc12"
    And the containers tool prints "pull access denied" and exits with status 1
    When the main window invokes "docker:start" with the payload {"folder":"abc12"}
    Then the call succeeds
    And the returned value is {"ok":false,"output":"pull access denied","truncated":false}

  Scenario: Stopping a cluster takes its project down
    Given a saved local cluster "abc12"
    When the main window invokes "docker:stop" with the payload {"folder":"abc12"}
    Then the call succeeds
    And the containers tool was asked to take down the project of "abc12"

  Scenario: The page can ask whether a cluster has containers
    Given a saved local cluster "abc12"
    And the containers tool lists the containers "cassandra_abc12-cassandra-0-1"
    When the main window invokes "docker:is-running" with the payload {"folder":"abc12"}
    Then the returned value is true

  Scenario: The ports of a cluster are read from its compose file
    Given a saved local cluster "abc12" whose compose file maps AxonOps to 33787 and Cassandra to 41773
    When the main window invokes "docker:ports" with the payload {"folder":"abc12"}
    Then the returned value is {"axonops":33787,"cassandra":41773}

  Scenario: Cancelling when nothing runs finds nothing to cancel
    Given a saved local cluster "abc12"
    When the main window invokes "docker:cancel" with the payload {"folder":"abc12"}
    Then the returned value is false

  Scenario: A cluster with containers is not deleted
    Given a saved local cluster "abc12"
    And the containers tool lists the containers "cassandra_abc12-cassandra-0-1"
    When the main window invokes "docker:delete" with the payload {"folder":"abc12"}
    Then the call fails with the error "docker: project is running"
    And the folder of "abc12" still exists

  Scenario: A stopped cluster is deleted with its folder
    Given a saved local cluster "abc12"
    And the containers tool lists no containers
    When the main window invokes "docker:delete" with the payload {"folder":"abc12"}
    Then the call succeeds
    And the folder of "abc12" is gone
    And the project list has 0 local clusters

  Scenario: A stopped cluster can be deleted and its files kept
    Given a saved local cluster "abc12"
    And the containers tool lists no containers
    When the main window invokes "docker:delete" with the payload {"folder":"abc12","keepFiles":true}
    Then the call succeeds
    And the folder of "abc12" still exists
    And the project list has 0 local clusters

  Scenario Outline: A folder that is not a cluster ID never reaches the containers tool
    Given a saved local cluster "abc12"
    When the main window invokes "docker:<channel>" with the payload {"folder":"<folder>"}
    Then the call is refused
    And the refusal does not contain "<folder>"
    And the containers tool was never run

    Examples:
      | channel    | folder          |
      | start      | ../abc12        |
      | start      | /etc            |
      | stop       | abc12/../abc12  |
      | is-running | abc12;rm -rf    |
      | ports      | ABC12           |
      | delete     | .               |

  Scenario Outline: A payload the channel does not take is refused
    Given a saved local cluster "abc12"
    When the main window invokes "docker:<channel>" with the payload <payload>
    Then the call is refused as an invalid payload
    And the containers tool was never run

    Examples:
      | channel | payload                                      |
      | start   | {"folder":"abc12","args":["--privileged"]}   |
      | start   | {"folder":"abc12","command":"sh"}            |
      | stop    | {"folder":12345}                             |
      | create  | {"nodes":2,"image":"evil"}                   |
      | create  | {"name":["a"]}                               |
      | delete  | {"folder":"abc12","keepFiles":"yes"}         |
      | check   | {"tool":"/tmp/x"}                            |
      | projects | []                                           |

  Scenario Outline: Only the main window may use the local clusters
    Given a saved local cluster "abc12"
    When the intro window invokes "docker:<channel>" with the payload {"folder":"abc12"}
    Then the call is refused for this window
    And the containers tool was never run

    Examples:
      | channel    |
      | check      |
      | projects   |
      | create     |
      | ports      |
      | is-running |
      | start      |
      | stop       |
      | cancel     |
      | delete     |

  Scenario: A call that was cancelled does not run the containers tool
    Given a saved local cluster "abc12"
    When the main window invokes "docker:start" after cancelling the call with the payload {"folder":"abc12"}
    Then the call fails because it was cancelled
    And the containers tool was never run

  Scenario: An error names no path and no output
    Given a saved local cluster "abc12"
    And the containers tool cannot be started
    When the main window invokes "docker:start" with the payload {"folder":"abc12"}
    Then the call is refused
    And the refusal does not contain "permission denied"
    And the refusal names no path
