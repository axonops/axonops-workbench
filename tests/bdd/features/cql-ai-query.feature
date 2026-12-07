# In AI mode a session's editor takes a question in plain language. The model
# answers on the session's own schema, through the session the connection
# opened, so the credentials, the SSH tunnel and the TLS settings are those of
# the connection. Nothing generated is run here: the answer goes back to the
# web view, which runs a read at once and asks before it runs a statement that
# changes data. The provider and its key are read in Go, never from the web
# view.
Feature: Asking a session in plain language
  As a workbench user
  I want to ask a connected cluster a question in plain language
  So that I get the CQL that answers it without writing it myself

  Background:
    Given a cluster that accepts connections
    And an AI provider is set up

  Scenario: A question is answered with CQL that reads, and nothing is run
    Given the model answers "ten latest orders" with the read "SELECT * FROM shop.orders LIMIT 10"
    And a connection request for host "10.0.0.5"
    When I connect
    And I ask the session "ten latest orders"
    Then the operation succeeds
    And the answer is the CQL "SELECT * FROM shop.orders LIMIT 10"
    And the answer is not marked as changing data
    And the cluster ran no statement since the question
    And the model was built on the session the connection opened

  Scenario: A statement that changes data is marked so and is not run
    Given the model answers "remove the test orders" with the change "DELETE FROM shop.orders WHERE id = 7"
    And a connection request for host "10.0.0.5"
    When I connect
    And I ask the session "remove the test orders"
    Then the operation succeeds
    And the answer is the CQL "DELETE FROM shop.orders WHERE id = 7"
    And the answer is marked as changing data
    And the cluster ran no statement since the question

  Scenario: The model asks back and the reply continues the conversation
    Given the model asks "which table?" with the options "orders, orders_by_day" when asked "latest orders"
    And the model answers the reply "orders" with the read "SELECT * FROM shop.orders LIMIT 10"
    And a connection request for host "10.0.0.5"
    When I connect
    And I ask the session "latest orders"
    Then the answer asks "which table?" with the options "orders, orders_by_day"
    When I reply "orders" in the conversation
    Then the operation succeeds
    And the answer is the CQL "SELECT * FROM shop.orders LIMIT 10"

  Scenario: The question goes through the connection's SSH tunnel and TLS settings
    Given the SSH tunnel "tunnel-1" is open on local port 45001
    And the model answers "ten latest orders" with the read "SELECT * FROM shop.orders LIMIT 10"
    And a connection request that names only the tunnel "tunnel-1"
    And the request enables TLS
    When I connect
    And I ask the session "ten latest orders"
    Then the operation succeeds
    And the cluster was contacted at host "127.0.0.1" on port 45001
    And the cluster was asked to use TLS
    And the model was built on the session the connection opened

  Scenario: A question on a connection that could not be opened is refused
    Given the cluster fails to open sessions with a cql connect error
    And a connection request for host "10.0.0.5"
    When I connect
    Then the operation fails with a cql connect error
    When I refer to a session that does not exist
    And I ask the session "ten latest orders"
    Then the operation fails with a cql unknown session error
    And the model was not asked

  Scenario: A question is refused when no AI provider is set up
    Given no AI provider is set up
    And a connection request for host "10.0.0.5"
    When I connect
    And I ask the session "ten latest orders"
    Then the operation fails with a cql ai not configured error
    And the model was not asked

  Scenario: A provider failure carries none of the provider's text
    Given the model fails with "401 invalid x-api-key sk-ant-do-not-leak"
    And a connection request for host "10.0.0.5"
    When I connect
    And I ask the session "ten latest orders"
    Then the operation fails with a cql ai provider error
    And nothing returned to the web view mentions "sk-ant-do-not-leak"

  Scenario Outline: A question that cannot be sent is refused before the model
    Given a connection request for host "10.0.0.5"
    When I connect
    And I ask the session a question described as "<question>"
    Then the operation fails with a cql invalid request error
    And the model was not asked

    Examples:
      | question                  |
      | empty                     |
      | longer than the size limit |
      | holding a NUL character   |
