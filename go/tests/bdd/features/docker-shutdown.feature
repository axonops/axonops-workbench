# When the app closes, the saved clusters this run started or saw running are
# stopped. (The Electron app stopped every saved cluster; a second app or an
# early exit must not stop clusters it never touched.) It happens at most once,
# with limited parallelism, and a start still running is cancelled first.
#
# Waits: holding the stops lets the number running at once be counted without
# guessing how long a stop takes; the one fixed wait is a 100 ms quiet period
# in which a third stop would show up if the limit were not enforced.
# Isolation: no real containers tool is run.
Feature: Shutting down local clusters
  As a workbench user
  I want my local clusters to stop when I close the app
  So that containers do not keep running in the background

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed

  Scenario: Every cluster started in this run is stopped once
    Given a saved local cluster "aaa11"
    And a saved local cluster "bbb22"
    And a saved local cluster "ccc33"
    And local cluster "aaa11" was started in this run
    And local cluster "bbb22" was started in this run
    And local cluster "ccc33" was started in this run
    When the app shuts down
    And the app shuts down again
    Then the containers tool took down the clusters "aaa11, bbb22, ccc33" once each

  Scenario: At most two clusters are stopped at the same time
    Given a saved local cluster "aaa11"
    And a saved local cluster "bbb22"
    And a saved local cluster "ccc33"
    And a saved local cluster "ddd44"
    And local cluster "aaa11" was started in this run
    And local cluster "bbb22" was started in this run
    And local cluster "ccc33" was started in this run
    And local cluster "ddd44" was started in this run
    And every stop is held until it is released
    When the app starts shutting down
    Then exactly two clusters are being stopped while the others wait
    When the held stops are released
    Then shutdown completes
    And the containers tool took down the clusters "aaa11, bbb22, ccc33, ddd44" once each

  Scenario: A cluster this run never touched is left alone
    Given a saved local cluster "aaa11"
    And a saved local cluster "bbb22"
    And a saved local cluster "ccc33"
    And local cluster "aaa11" was started in this run
    And local cluster "bbb22" was seen running in this run
    When the app shuts down
    Then the containers tool took down the clusters "aaa11, bbb22" once each

  Scenario: A start in progress is cancelled
    Given a saved local cluster "aaa11"
    And the containers tool never finishes unless it is cancelled
    And a start of local cluster "aaa11" is in progress
    When the app shuts down
    Then the start that was in progress ends with a cancelled error

  Scenario: A cluster cannot be started after shutdown
    Given a saved local cluster "aaa11"
    When the app shuts down
    And I start local cluster "aaa11"
    Then the operation fails with a shut down local clusters error

  Scenario: A cluster cannot be created after shutdown
    When the app shuts down
    And I create a local cluster
    Then the operation fails with a shut down local clusters error

  Scenario: A cluster stopped in this run is not stopped again
    Given a saved local cluster "aaa11"
    And local cluster "aaa11" was started in this run
    When I stop local cluster "aaa11"
    And the app shuts down
    Then the containers tool took down the clusters "aaa11" once each

  Scenario: Without a containers tool shutdown does nothing
    Given a saved local cluster "aaa11"
    And local cluster "aaa11" was started in this run
    And the containers tool is not installed
    When the app shuts down
    Then the containers tool took down no cluster
