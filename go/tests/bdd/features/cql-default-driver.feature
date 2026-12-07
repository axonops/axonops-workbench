# The module does not depend on the cqlai library unless it is built with the
# cqlai_public tag. Without it the application starts and every attempt to
# connect says so plainly.
Feature: Default build without the cqlai library
  As a workbench maintainer
  I want the application to start without the cqlai dependency
  So that the module builds until the library is enabled

  Background:
    Given the application uses the default driver
    And a connection request for host "db.example.com"

  Scenario: Connecting reports that the option is not supported
    When I connect
    Then the operation fails with a cql unsupported option error

  Scenario: Testing a connection reports that the option is not supported
    When I test the connection
    Then the operation fails with a cql unsupported option error

  Scenario: A request that is malformed is still rejected first
    Given a connection request for host ""
    When I connect
    Then the operation fails with a cql invalid request error
