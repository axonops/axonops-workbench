# Every call runs in its own worker and the number of workers is bounded.
# A caller that gives up returns at once but its worker keeps its slot until it
# really ends, so abandoned work cannot pile up. A call that runs too long
# fails with a timeout, and a shut down service refuses new work.
#
# The slow file read is scripted: it reports when it has begun and waits for a
# release or for its context, so nothing here sleeps. The time limit scenario
# uses a limit of 1 millisecond against a read that never returns.
#
# Isolation: no files are used. Safe to run in parallel.
Feature: Bounded background work
  As a workbench user
  I want slow or stuck work to stay contained
  So that one bad file cannot make the app pile up work or hang

  Background:
    Given a file read that stays stuck

  Scenario: A call waiting for a slot gives up when its context is cancelled
    Given the transform service runs 1 call at a time
    And I start reading a blob
    When I start another read and cancel it
    Then the operation fails with a cancelled error
    And only 1 read began
    When the stuck read is released
    Then the operation succeeds

  Scenario: A call that runs too long times out
    Given a transform call may run for 1 millisecond
    When I read a blob from the stuck file
    Then the operation fails with a transform timeout error

  Scenario: A call after shutdown is refused
    Given a transform service
    When I shut the transform service down
    And I read a blob from the stuck file
    Then the operation fails with a shut down transform error
