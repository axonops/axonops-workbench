# A local cluster is a folder with a compose file and an entry in the project
# list. Creating one writes both and starts nothing. The web view only names
# the cluster, its Cassandra version and its size; the folder, the ports and
# the compose text are chosen by the service. Ports are picked from the
# operating system, not from a table, so scenarios check that they are
# distinct, not what they are.
#
# Leaving AxonOps out removes the dashboard, the server and the opensearch
# service they use; the Electron app left opensearch in. The unit tests of the
# compose text check that, so it is not asserted here.
#
# Isolation: every scenario works in its own temporary folder and no real
# containers tool is run: the tool is a recording stand-in.
Feature: Creating local clusters
  As a workbench user
  I want to create a local Cassandra cluster from a few choices
  So that I can try the workbench without setting a cluster up by hand

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed

  Scenario: A cluster is created with the defaults
    When I create a local cluster
    Then the operation succeeds
    And the new local cluster is saved with 3 nodes for Cassandra version "5.0"
    And its compose file defines 3 Cassandra nodes
    And its compose file defines the AxonOps services
    And every Cassandra node has its own host port
    And every published port of its compose file is bound to the loopback address
    And the containers tool was never run

  Scenario: The choices are kept
    When I create a local cluster named "Team sandbox" for Cassandra version "4.1" with 2 nodes
    Then the operation succeeds
    And the new local cluster is saved as "Team sandbox" with 2 nodes for Cassandra version "4.1"
    And its compose file defines 2 Cassandra nodes

  Scenario: AxonOps can be left out
    When I create a local cluster without AxonOps
    Then the operation succeeds
    And its compose file has no AxonOps services
    And its compose file still defines 3 Cassandra nodes

  Scenario: Two clusters never share a folder or a Cassandra port
    When I create a local cluster with 3 nodes
    And I create another local cluster with 3 nodes
    Then the operation succeeds
    And the project list has 2 local clusters
    And the two clusters have different folders and no Cassandra port in common

  Scenario Outline: A request outside the allowed choices is refused
    When I create a local cluster that asks for <choice>
    Then the operation fails with a rejected local cluster request error
    And the project list has 0 local clusters
    And no cluster folder was left behind

    Examples:
      | choice                      |
      | -1 nodes                    |
      | 21 nodes                    |
      | the version "latest"        |
      | the version "5.0 image: x"  |
      | the version "1.2.3.4"       |
      | a name with a line break    |
      | a name with a NUL byte      |
      | a name of 129 characters    |

  Scenario: Only a limited number of clusters can be saved
    Given at most 2 local clusters may be saved
    When I create a local cluster
    And I create another local cluster
    And I create another local cluster
    Then the operation fails with a too many local clusters error
    And the project list has 2 local clusters

  Scenario: A damaged project list is never overwritten
    Given the saved project list is damaged
    When I create a local cluster
    Then the operation fails with a local cluster storage error
    And the project list file still holds the damaged text

  Scenario: A request that was already cancelled does nothing
    When I create a local cluster after the request was cancelled
    Then the operation fails with a cancelled error
    And the project list has 0 local clusters
