# Needs a Cassandra node on CASSANDRA_HOST:CASSANDRA_PORT (default
# 127.0.0.1:9042) with the e2e.greetings table the seed program writes
# (tests/e2e/cassandra/seed). CI starts a Cassandra 3.11 node on the
# Windows runner.
#
# Each scenario makes its own workspace and connection, with a unique name,
# and its cleanup closes the connection's work area and deletes the workspace
# (and with it the connection), so the next scenario and the workspaces
# feature start from an empty install. The invalid case queries a table that
# does not exist, which the server refuses.
Feature: Querying a Cassandra node

  Background:
    Given the workbench has started
    And I am connected to the local Cassandra node

  Scenario: A query returns the rows of a table
    When I run the statement "SELECT * FROM e2e.greetings;"
    Then the result has a row whose "message" is "hello from cassandra"

  Scenario: A query for a table that does not exist shows an error
    When I run the statement "SELECT * FROM e2e.no_such_table;"
    Then the statement fails
