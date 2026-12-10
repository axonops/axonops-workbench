# The containers tool gets an environment of its own, without the secrets the
# app may hold, and neither errors nor the session log carry paths or what the
# tool printed.
#
# Isolation: no real containers tool is run.
Feature: What the containers tool sees and what leaks
  As a workbench user
  I want the containers tool to run with a minimal environment
  So that secrets of the app never reach a child process or a log

  Background:
    Given an empty workbench folder
    And the containers tool docker is installed
    And a saved local cluster "abc12"

  Scenario: Only the variables the tool needs are passed on
    Given the app environment holds the variable "APP_SECRET_TOKEN" with the value "hunter2-token"
    And the app environment holds the variable "DOCKER_HOST" with the value "unix:///run/user/1000/docker.sock"
    When I start local cluster "abc12"
    Then the containers tool did not get the variable "APP_SECRET_TOKEN"
    And the containers tool got the variable "DOCKER_HOST" with the value "unix:///run/user/1000/docker.sock"
    And the containers tool got a PATH that holds the folder of the tool

  Scenario: Folders added in the settings are searched, others are ignored
    Given the settings add the folder "tools" for the containers tool and the relative folder "relative/bin"
    When I start local cluster "abc12"
    Then the containers tool was found in the added folder
    And the PATH of the containers tool has no relative folder

  Scenario: A folder inside the app's files is never searched for the tool
    Given the settings add a folder inside the app's files holding a containers tool
    When I start local cluster "abc12"
    Then the operation fails with a missing containers tool error
    And the containers tool was never run

  Scenario: The PATH of the tool is the system PATH and the folder of the tool
    Given the settings add the folder "tools" for the containers tool and the relative folder "relative/bin"
    When I start local cluster "abc12"
    Then the PATH of the containers tool holds no folder of the app's files
    And the PATH of the containers tool has no relative folder

  Scenario: The session log has no output and no paths
    Given the containers tool prints "token=hunter2-output" and exits with status 0
    When I start local cluster "abc12"
    And I stop local cluster "abc12"
    Then the session log names the project "cassandra_abc12"
    And the session log holds neither the output of the tool nor a folder path

  Scenario: Errors are bare
    Given the containers tool cannot be started
    When I start local cluster "abc12"
    Then the error text names no path
