# Schema metadata is read through the same session as statements, one call at
# a time, with its own time limit and a cap on the size of every list.
Feature: Reading schema metadata
  As a workbench user
  I want to browse keyspaces, tables and their definitions
  So that I can explore a cluster without writing CQL

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"

  Scenario: Keyspaces are listed, virtual ones marked
    Given the cluster has these keyspaces:
      | name          | virtual |
      | shop          | no      |
      | system_views  | yes     |
    And I connect
    When I list the keyspaces
    Then I receive these keyspaces:
      | name          | virtual |
      | shop          | no      |
      | system_views  | yes     |

  Scenario: A cluster without user keyspaces lists none
    Given I connect
    When I list the keyspaces
    Then I receive 0 entries

  Scenario: Tables of a keyspace are listed
    Given the keyspace "shop" has these tables:
      | name   | virtual |
      | orders | no      |
      | users  | no      |
    And I connect
    When I list the tables of keyspace "shop"
    Then I receive these tables:
      | name   | virtual |
      | orders | no      |
      | users  | no      |

  Scenario: What a keyspace holds besides tables is listed by kind
    Given the keyspace "shop" holds these objects:
      | kind    | name         |
      | views   | orders_by_id |
      | indexes | users_email  |
      | types   | address      |
    And I connect
    When I list the other objects of keyspace "shop"
    Then I receive these objects:
      | kind    | name         |
      | views   | orders_by_id |
      | indexes | users_email  |
      | types   | address      |

  Scenario: A table is described with its keys
    Given the table "orders" of keyspace "shop" has these columns:
      | name    | type      | kind          | position | clusteringOrder |
      | user_id | uuid      | partition_key | 0        | none            |
      | placed  | timestamp | clustering    | 0        | desc            |
      | total   | decimal   | regular       | -1       | none            |
    And I connect
    When I describe the table "orders" of keyspace "shop"
    Then I receive 3 entries
    And the table description lists the partition keys "user_id" and the clustering keys "placed"

  Scenario Outline: The DDL of each kind of object can be asked for
    Given I connect
    When I ask for the DDL of kind "<kind>" for keyspace "<keyspace>" and name "<name>"
    Then I receive the DDL "DDL kind=<kind> keyspace=<keyspace> name=<name>"

    Examples:
      | kind       | keyspace | name       |
      | cluster    |          |            |
      | keyspace   | shop     |            |
      | tables     | shop     | orders     |
      | views      | shop     | v1         |
      | indexes    | shop     | i1         |
      | types      | shop     | t1         |
      | functions  | shop     | f1         |
      | aggregates | shop     | a1         |
      | triggers   | shop     | orders.tr1 |

  Scenario Outline: A DDL request that does not fit its kind is rejected
    Given I connect
    When I ask for the DDL of kind "<kind>" for keyspace "<keyspace>" and name "<name>"
    Then the operation fails with a cql invalid request error

    Examples:
      | kind     | keyspace | name   |
      | cluster  | shop     |        |
      | cluster  |          | orders |
      | keyspace |          |        |
      | keyspace | shop     | orders |
      | tables   | shop     |        |
      | tables   |          | orders |
      | indexes  | shop     |        |
      | sequence | shop     | s1     |
      |          |          |        |
      | triggers | shop     | tr1    |
      | triggers | shop     | a.b.c  |
      | tables   | shop     | a.b    |
      | views    | shop     | v 1    |
      | tables   | sh op    | orders |

  Scenario Outline: A keyspace or table name that is empty is rejected
    Given I connect
    When I <request>
    Then the operation fails with a cql invalid request error

    Examples:
      | request                                           |
      | list the tables of keyspace ""                    |
      | list the other objects of keyspace ""             |
      | describe the table "orders" of keyspace ""        |
      | describe the table "" of keyspace "shop"          |

  Scenario: The trace of a traced statement can be read
    Given statements are run with tracing
    And I connect
    And I execute "SELECT * FROM t"
    When I ask for the trace
    Then the operation succeeds
    And I receive a trace with the step "Parsing statement"

  Scenario: A session that has traced nothing has no trace
    Given I connect
    When I ask for the trace
    Then the operation fails with a cql no trace error

  Scenario: A list longer than the cap is cut to the cap
    Given a metadata list may hold at most 50 entries
    And the cluster has 80 keyspaces
    And I connect
    When I list the keyspaces
    Then I receive 50 entries
