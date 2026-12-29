# The query editor sends cqlsh shell commands (TRACING, CONSISTENCY, SERIAL
# CONSISTENCY, PAGING) down the same channel as CQL. They are answered in the
# words of cqlsh and kept for the session, never sent to the cluster as CQL:
# the consistency level, the page size and tracing go with the statements that
# follow. The commands this build cannot run are answered with a fixed text
# that repeats nothing of the input. Only a statement that starts with a shell
# word is one: the same words inside a string or a comment are CQL.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: cqlsh shell commands behind pty:command
  As a workbench user
  I want TRACING, CONSISTENCY and PAGING to work in the query editor
  So that I can trace a query and change how it runs, as I did in cqlsh

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}

  Scenario Outline: Tracing is switched in the words of cqlsh and never sent to the cluster
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "TRACING"
    And the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "<message>"
    And the cluster ran no statement

    Examples:
      | command           | message                        |
      | "TRACING ON"      | Now Tracing is enabled         |
      | "TRACING ON;"     | Now Tracing is enabled         |
      | "  tracing   on " | Now Tracing is enabled         |
      | "tracing off"     | Disabled Tracing.              |
      | "TRACING"         | Tracing is currently disabled. |

  Scenario: With tracing on, a statement is traced and its output names the trace session
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"TRACING ON","blockID":"blk1"}
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"SELECT * FROM ks.t","blockID":"blk2"}
    Then reply 1 on "pty:data:connection-aaaa111111" has "output.identifier" equal to "SELECT"
    And reply 1 on "pty:data:connection-aaaa111111" has "output.data.traceSessionId" equal to "8f1a6b40-0000-11ef-8000-0242ac110002"
    And the call made 1 reply on "pty:data:connection-aaaa111111"
    And the reply on "pty:data:connection-aaaa111111" does not contain "TRACE"
    And the cluster traced the statement
    And the cluster was asked for no trace session

  Scenario: Switching tracing off stops the traces
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"TRACING ON","blockID":"blk1"}
    And the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"TRACING OFF","blockID":"blk1"}
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"SELECT * FROM ks.t","blockID":"blk2"}
    Then reply 1 on "pty:data:connection-aaaa111111" has "output.identifier" equal to "SELECT"
    And the reply on "pty:data:connection-aaaa111111" has no "output.data.traceSessionId"
    And the cluster did not trace the last statement

  Scenario Outline: Tracing words inside a statement are CQL, not a command
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<statement>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "<identifier>"
    And the cluster did not trace the last statement

    Examples:
      | statement                                  | identifier |
      | "SELECT 'TRACING ON' FROM ks.t"            | SELECT     |
      | "-- TRACING ON\\nSELECT * FROM ks.t"        | --         |
      | "/* TRACING ON */ SELECT * FROM ks.t"      | /*         |

  Scenario: Two commands in one run are improper and change nothing
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"TRACING ON; SELECT 1","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Improper TRACING command."
    And the cluster ran no statement

  Scenario: The consistency level is kept and sent with the following statements
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"consistency local_quorum;","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Consistency level set to LOCAL_QUORUM."
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"SELECT * FROM ks.t","blockID":"blk2"}
    Then the cluster ran the statement at the consistency "LOCAL_QUORUM"

  Scenario: The bare command says the current level
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"CONSISTENCY","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Current consistency level is LOCAL_ONE."

  Scenario Outline: A level that is not one is improper and the level stays
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"CONSISTENCY ONE","blockID":"blk1"}
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk2"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "<message>"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"CONSISTENCY","blockID":"blk3"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Current consistency level is ONE."

    Examples:
      | command                          | message                                 |
      | "CONSISTENCY SOMETIMES"          | Improper CONSISTENCY command.           |
      | "CONSISTENCY SERIAL"             | Improper CONSISTENCY command.           |
      | "CONSISTENCY ONE TWO"            | Improper CONSISTENCY command.           |
      | "SERIAL CONSISTENCY ONE"         | Improper SERIAL CONSISTENCY command.    |
      | "SERIAL ONE"                     | Improper SERIAL CONSISTENCY command.    |

  Scenario Outline: The serial consistency level cannot be set, and the command says so
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to false
    And the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "SERIAL CONSISTENCY is not available in this build [unsupported]"

    Examples:
      | command                           |
      | "SERIAL CONSISTENCY LOCAL_SERIAL" |
      | "SERIAL CONSISTENCY SERIAL"       |
      | "SERIAL CONSISTENCY"              |

  Scenario: The page size is kept within the bound and sent with the following statements
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"PAGING 25","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Page size: 25"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"SELECT * FROM ks.t","blockID":"blk2"}
    Then the cluster ran the last statement with a page of 25 rows

  Scenario Outline: A page size out of bounds is improper
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Improper PAGING command."

    Examples:
      | command         |
      | "PAGING 0"      |
      | "PAGING -5"     |
      | "PAGING 5001"   |
      | "PAGING lots"   |

  Scenario: Paging off and on
    Given the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"PAGING OFF","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Disabled Query paging."
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"PAGING ON","blockID":"blk2"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Now Query paging is enabled\nPage size: 100"

  Scenario Outline: A command this build cannot run is answered with a fixed text that repeats nothing
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "<name> is not available in this build [unsupported]"
    And the reply on "pty:data:connection-aaaa111111" has "output.allCompleted" equal to true
    And the reply on "pty:data:connection-aaaa111111" does not contain "private"
    And the reply on "pty:data:connection-aaaa111111" does not contain "Zq9"
    And the cluster ran no statement

    Examples:
      | command                                    | name    |
      | "COPY ks.t TO '/home/private/out.csv'"     | COPY    |
      | "capture '/home/private/out.txt'"          | CAPTURE |
      | "SHOW HOST"                                | SHOW    |
      | "LOGIN admin Zq9!pw"                       | LOGIN   |
      | "CLEAR"                                    | CLEAR   |
      | "EXPAND ON"                                | EXPAND  |
      | "SOURCE '/home/private/seed.cql'"          | SOURCE  |
