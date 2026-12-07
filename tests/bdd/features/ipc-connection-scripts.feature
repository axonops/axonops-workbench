# A saved connection can run programs before it connects and after it
# disconnects. Electron ran any path written in cqlsh.rc through a shell. Here a
# program is picked in a file dialog, approved by the person in a native box
# that Go shows, and run directly: no shell, no arguments, a minimal
# environment, a time limit and an output limit. The page names a program by
# the ID it was given and never sees a path or what the program printed.
#
# Isolation: each scenario works in its own temporary workbench folder and its
# own folder of programs; both are removed in the After hook. The programs are
# shell scripts, so the feature is for Unix systems.
Feature: Programs run with a saved connection
  As a workbench user
  I want to approve programs that run before and after a connection
  So that a VPN or a ticket step is done for me, and nothing else can run

  Background:
    Given an empty workbench folder

  Scenario: An approved and enabled program runs and the answer says so
    Given the ipc layer over the real files and scripts services
    And a program "first.sh" with the body:
      """
      touch ran-first
      echo secret-output
      """
    When the main window picks the program "first.sh"
    And the main window adds the picked program to the "pre" phase of connection "c1"
    Then the call succeeds
    And the programs are not enabled
    When the confirmation box will be answered with "allow"
    And the main window enables the programs of connection "c1"
    Then the programs are enabled
    When the main window runs the "pre" programs of connection "c1"
    Then the run succeeded with 1 program
    And the marker "ran-first" exists
    And the answers hold neither a path nor program output

  Scenario: Programs that were approved but not enabled do not run
    Given the ipc layer over the real files and scripts services
    And a program "first.sh" with the body:
      """
      touch ran-first
      """
    When the main window picks the program "first.sh"
    And the main window adds the picked program to the "pre" phase of connection "c1"
    And the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-disabled"
    And the marker "ran-first" does not exist

  Scenario: A cancelled confirmation leaves the programs off
    Given the ipc layer over the real files and scripts services
    And a program "first.sh" with the body:
      """
      touch ran-first
      """
    When the main window picks the program "first.sh"
    And the main window adds the picked program to the "pre" phase of connection "c1"
    Then the call succeeds
    When the confirmation box will be answered with "cancel"
    And the main window enables the programs of connection "c1"
    Then the programs are not enabled
    When the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-disabled"
    And the marker "ran-first" does not exist

  Scenario: A program that fails stops the run and only its status is reported
    Given the ipc layer over the real files and scripts services
    And a program "fails.sh" with the body:
      """
      echo secret-output
      exit 3
      """
    And a program "after.sh" with the body:
      """
      touch ran-after
      """
    And the program "fails.sh" is approved and enabled for the "pre" phase of connection "c1"
    And the program "after.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-failed"
    And the run failed at program 1 of 2 with the exit status 3
    And the marker "ran-after" does not exist
    And the answers hold neither a path nor program output

  Scenario: A program that runs too long is stopped
    Given the ipc layer over the real files and scripts services with a time limit of 300 milliseconds and an output limit of 4096 bytes
    And a program "slow.sh" with the body:
      """
      sleep 30
      """
    And the program "slow.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-timeout"

  Scenario: A program that prints too much is stopped
    Given the ipc layer over the real files and scripts services with a time limit of 20000 milliseconds and an output limit of 1024 bytes
    And a program "loud.sh" with the body:
      """
      yes secret-output
      """
    And the program "loud.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-output"
    And the answers hold neither a path nor program output

  Scenario: A program that changed after it was approved does not run
    Given the ipc layer over the real files and scripts services
    And a program "first.sh" with the body:
      """
      touch ran-first
      """
    And the program "first.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the program "first.sh" is rewritten with the body:
      """
      touch ran-evil
      """
    And the main window runs the "pre" programs of connection "c1"
    Then the run failed with the code "script-changed"
    And the marker "ran-evil" does not exist

  Scenario: A program only gets the minimal environment
    Given the ipc layer over the real files and scripts services
    And the environment variable "WORKBENCH_TEST_SECRET" is set
    And a program "env.sh" with the body:
      """
      env > environment.txt
      """
    And the program "env.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the main window runs the "pre" programs of connection "c1"
    Then the run succeeded with 1 program
    And the program's environment lacks "WORKBENCH_TEST_SECRET"

  Scenario: Changing the list switches the programs off
    Given the ipc layer over the real files and scripts services
    And a program "first.sh" with the body:
      """
      touch ran-first
      """
    And a program "second.sh" with the body:
      """
      touch ran-second
      """
    And the program "first.sh" is approved and enabled for the "pre" phase of connection "c1"
    When the main window picks the program "second.sh"
    And the main window adds the picked program to the "post" phase of connection "c1"
    Then the programs are not enabled

  Scenario: Programs that cannot be run are refused when they are added
    Given the ipc layer over the real files and scripts services
    And a program "plain.sh" with the body:
      """
      exit 0
      """
    And the program "plain.sh" loses its execute permission
    And a program "inroots.sh" in the files roots with the body:
      """
      exit 0
      """
    When the main window picks the program "plain.sh"
    And the main window adds the picked program to the "pre" phase of connection "c1"
    Then the call is refused with the text "file refused"
    When the main window picks the program "inroots.sh"
    And the main window adds the picked program to the "pre" phase of connection "c1"
    Then the call is refused with the text "file refused"
    When the main window lists the programs of connection "c1"
    Then the connection has no programs

  Scenario Outline: A page cannot give a path or anything but a grant
    Given the ipc layer over the real files and scripts services
    When the main window invokes "scripts:add" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | payload                                                                                  |
      | {"workspaceID":"w1","connectionID":"c1","phase":"pre","grant":"/bin/sh"}                 |
      | {"workspaceID":"w1","connectionID":"c1","phase":"pre","grant":"00ff","path":"/bin/sh"}   |
      | {"workspaceID":"w1","connectionID":"c1","phase":"pre"}                                   |
      | {"workspaceID":"","connectionID":"c1","phase":"pre","grant":"00ff"}                      |

  Scenario Outline: Bad names and phases are refused
    Given the ipc layer over the real files and scripts services
    When the main window invokes "scripts:run" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | payload                                                              |
      | {"workspaceID":"w1","connectionID":"c1","phase":"during"}            |
      | {"workspaceID":"../w1","connectionID":"c1","phase":"pre"}            |
      | {"workspaceID":"w1","connectionID":"c1","phase":"pre","args":["-x"]} |
      | {"workspaceID":"w1","connectionID":"c1","phase":"pre","path":"/bin/true"} |

  Scenario: The webview of a remote page and the intro window cannot use the channels
    Given the ipc layer over the real files and scripts services
    When the intro window invokes "scripts:run" with the payload {"workspaceID":"w1","connectionID":"c1","phase":"pre"}
    Then the call is refused for this window
