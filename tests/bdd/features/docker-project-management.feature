# The project list is the file the Electron app wrote, so clusters made by
# older versions are listed and keep their fields. A project is named by its
# folder ID and the web view never sees a path.
#
# Isolation: no real containers tool is run.
Feature: Managing local clusters
  As a workbench user
  I want to list, inspect and delete local clusters
  So that I can keep my sandbox tidy

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed

  Scenario: Clusters made by the previous version are listed
    Given a project list written by the previous version holding "a0a53"
    When I list the local clusters
    Then the operation succeeds
    And the listed local clusters are "a0a53"
    And "a0a53" is listed with Cassandra port 54543 and 1 node

  Scenario: Unusable list entries are not listed
    Given a project list with an entry whose folder is "../outside" next to the cluster "a0a53"
    When I list the local clusters
    Then the listed local clusters are "a0a53"

  Scenario: Unusable list entries are kept when the list is saved again
    Given a project list with an entry whose folder is "../outside" next to the cluster "a0a53"
    When I create a local cluster
    Then the operation succeeds
    And the project list file still holds the entry whose folder is "../outside"

  Scenario: A missing project list is an empty list
    When I list the local clusters
    Then the operation succeeds
    And the listed local clusters are none

  Scenario: Ports are read from the compose file
    Given a saved local cluster "abc12" whose compose file maps AxonOps to 33787 and Cassandra to 41773
    When I ask for the ports of "abc12"
    Then the operation succeeds
    And the ports are AxonOps 33787 and Cassandra 41773

  Scenario: Ports of a cluster that is not saved are refused
    When I ask for the ports of "zzz99"
    Then the operation fails with an unknown local cluster error

  Scenario: A cluster with containers is reported as running
    Given a saved local cluster "abc12"
    And the containers tool lists the containers "cassandra_abc12-cassandra-0-1"
    When I ask whether "abc12" is running
    Then the cluster is reported as running
    And the containers tool was asked to list the containers of the project of "abc12"

  Scenario: A cluster without containers is reported as not running
    Given a saved local cluster "abc12"
    And the containers tool lists no containers
    When I ask whether "abc12" is running
    Then the cluster is reported as not running

  Scenario: Deleting a cluster removes its folder and its entry
    Given a saved local cluster "abc12"
    And a saved local cluster "def34"
    When I delete local cluster "abc12"
    Then the operation succeeds
    And the listed local clusters after the change are "def34"
    And the folder of "abc12" is gone
    And the containers tool was only asked to list containers

  Scenario: A cluster with containers is not deleted
    Given a saved local cluster "abc12"
    And the containers tool lists the containers "cassandra_abc12-cassandra-0-1"
    When I delete local cluster "abc12"
    Then the operation fails with a running local cluster error
    And the folder of "abc12" still exists
    And the listed local clusters after the change are "abc12"

  Scenario: Files can be kept when a cluster is deleted
    Given a saved local cluster "abc12"
    When I delete local cluster "abc12" keeping its files
    Then the operation succeeds
    And the listed local clusters after the change are none
    And the folder of "abc12" still exists

  Scenario: Deleting a cluster that does not exist is refused
    When I delete local cluster "zzz99"
    Then the operation fails with an unknown local cluster error

  Scenario: A cluster whose folder is a link is not used
    Given a saved local cluster "abc12" whose folder is a link to somewhere else
    When I start local cluster "abc12"
    Then the operation fails with an unknown local cluster error
    And the containers tool was never run

  Scenario: The containers tool is checked
    Given the containers tool answers a version request
    When I check the containers tool
    Then the operation succeeds
    And the tool is reported as "docker" and installed and allowed for the user
    And the containers tool was asked for its version

  Scenario: A failing check that still prints a version counts as installed
    Given the containers tool prints "Docker Compose version v2.0.0" and exits with status 1
    When I check the containers tool
    Then the tool is reported as "docker" and installed and allowed for the user

  Scenario: A check of a tool that is not there says so
    Given the containers tool is not installed
    When I check the containers tool
    Then the operation succeeds
    And the tool is reported as "docker" and not installed

  Scenario: A user outside the docker group is told on Linux
    Given the user is not in the docker group
    When I check the containers tool
    Then the user is refused only on Linux

  Scenario: Podman does not need the docker group
    Given the selected containers tool is podman
    And the user is not in the docker group
    When I check the containers tool
    Then the tool is reported as "podman" and installed and allowed for the user
    And the containers tool was asked for its version
