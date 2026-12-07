# The renderer names its log files with an identifier of the machine. The raw
# machine ID is an identity other software relies on, so the main process
# answers with a keyed hash of it: the same on every call, not the ID.
#
# Isolation: each scenario builds its own registry over a fixed machine ID.
# Scenarios are parallel-safe.
Feature: A stable machine identifier that is not the machine ID
  As a workbench user
  I want my log files to carry an identifier of this machine
  So that logs from several machines can be told apart without exposing the machine ID

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services

  Scenario: The main window gets a 32 character hash, the same every time
    When the main window invokes "machine:id"
    Then the call succeeds
    And the returned text is 32 lower-case hex characters
    And the returned text does not contain "bdd-raw-machine-id"
    And a second call to "machine:id" returns the same text

  Scenario: A machine without an ID answers an empty text
    Given the machine has no ID
    And the ipc layer over the real files, crypto and keychain services
    When the main window invokes "machine:id"
    Then the returned value is ""

  Scenario: The intro window cannot ask for it
    When the intro window invokes "machine:id"
    Then the call is refused for this window

  Scenario: A payload is refused
    When the main window invokes "machine:id" with the payload {"raw":true}
    Then the call is refused as an invalid payload
