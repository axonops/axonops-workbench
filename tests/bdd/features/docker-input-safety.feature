# The web view names a cluster by its folder ID. The ID ends up in a folder
# name and in an argument of the containers tool, so anything that is not a
# short lowercase word is refused before a path is built or a process is run.
#
# Isolation: no real containers tool is run.
Feature: Local cluster names are checked
  As a workbench maintainer
  I want a hostile cluster name to be refused up front
  So that it cannot reach another folder or become an option of the tool

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed

  Scenario Outline: A cluster ID that is not a plain name is refused by every operation
    When I <operation> using the cluster ID <id>
    Then the operation fails with a rejected local cluster request error
    And the containers tool was never run

    Examples:
      | operation          | id                          |
      | start              | empty                       |
      | start              | "../outside"                |
      | start              | "a/b"                       |
      | start              | "a\\b"                      |
      | start              | "-p"                        |
      | start              | "--help"                    |
      | start              | "."                         |
      | start              | ".."                        |
      | start              | "ABC12"                     |
      | start              | "a b"                       |
      | start              | "a;touch x"                 |
      | start              | "a$(touch x)"               |
      | start              | of 33 characters            |
      | start              | with a NUL byte             |
      | stop               | "../outside"                |
      | stop               | "-p"                        |
      | stop               | empty                       |
      | ask the ports of   | "../outside"                |
      | ask if running     | "../outside"                |
      | ask if running     | "--all"                     |
      | delete             | "../outside"                |
      | delete             | empty                       |
      | cancel             | "../outside"                |

  Scenario: A delete with a hostile ID leaves other folders alone
    Given a saved local cluster "abc12"
    When I delete local cluster "../abc12"
    Then the operation fails with a rejected local cluster request error
    And the folder of "abc12" still exists
