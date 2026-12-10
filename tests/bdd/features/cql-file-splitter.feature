# A file of CQL is split here, because cqlai's own splitter is not public. A
# statement ends at a semicolon that is not inside a string, a quoted name, a
# $$ body or a comment; BEGIN ... APPLY BATCH is one statement; the cqlsh shell
# commands end at the line break too. The file is read through a grant of the
# open dialog, within caps on its size, its statements and their length.
Feature: Splitting a file of CQL statements
  As a workbench user
  I want a file of statements to be cut where cqlsh cuts it
  So that running a file does what running it in cqlsh would

  Scenario Outline: Where a statement ends
    When I split the CQL text "<text>"
    Then there are <count> statements
    And statement 1 is "<first>"

    Examples:
      | text                                                  | count | first                                  |
      | SELECT 1; SELECT 2;                                   | 2     | SELECT 1                               |
      | INSERT INTO t (a) VALUES ('x;y'); SELECT 2;           | 2     | INSERT INTO t (a) VALUES ('x;y')       |
      | INSERT INTO t (a) VALUES ('it''s; ok'); SELECT 2;     | 2     | INSERT INTO t (a) VALUES ('it''s; ok') |
      | SELECT "a;b" FROM t; SELECT 2;                        | 2     | SELECT "a;b" FROM t                    |
      | SELECT "a""; b" FROM t; SELECT 2;                     | 2     | SELECT "a""; b" FROM t                 |
      | SELECT 1 -- ; here\n; SELECT 2;                       | 2     | SELECT 1                               |
      | SELECT 1 // ; here\n; SELECT 2;                       | 2     | SELECT 1                               |
      | SELECT /* ; */ 1; SELECT 2;                           | 2     | SELECT   1                             |
      | SELECT '-- no', '/* no */' FROM t; SELECT 2;          | 2     | SELECT '-- no', '/* no */' FROM t      |
      | SELECT *\n  FROM t\n WHERE a = 1;\n                   | 1     | SELECT *\n  FROM t\n WHERE a = 1       |
      | INSERT INTO t (a) VALUES ('a\nb;c'); SELECT 1;        | 2     | INSERT INTO t (a) VALUES ('a\nb;c')    |
      | SELECT 1;\r\nSELECT 2;\r\n                            | 2     | SELECT 1                               |
      | INSERT INTO t (a) VALUES ('héllo ☃;'); SELECT 1;      | 2     | INSERT INTO t (a) VALUES ('héllo ☃;')  |
      | SELECT begin FROM t; SELECT 2;                        | 2     | SELECT begin FROM t                    |

  Scenario: Comments and empty statements alone are nothing to run
    When I split the CQL text "-- only a comment\n/* and another\nover lines */\n;;  "
    Then there are 0 statements

  Scenario: A function body between $$ is one statement
    When I split the CQL text:
      """
      CREATE FUNCTION f(a int) RETURNS NULL ON NULL INPUT RETURNS int LANGUAGE java AS $$
        int b = a; // it's; fine
        return b;
      $$;
      SELECT 1;
      """
    Then there are 2 statements
    And statement 2 is "SELECT 1"
    And statement 1 starts on line 1

  Scenario: A batch is one statement whatever semicolons it holds
    When I split the CQL text:
      """
      BEGIN UNLOGGED BATCH
        INSERT INTO t (a) VALUES (1);
        INSERT INTO t (a) VALUES ('APPLY BATCH;');
      APPLY BATCH;
      SELECT 1;
      """
    Then there are 2 statements
    And statement 2 is "SELECT 1"
    And statement 2 starts on line 5

  Scenario: The shell commands end at the line break
    When I split the CQL text "CONSISTENCY ONE\nTRACING ON\nUSE ks;\nDESCRIBE KEYSPACES\nSELECT 1;"
    Then there are 5 statements
    And statement 1 is "CONSISTENCY ONE"
    And statement 4 is "DESCRIBE KEYSPACES"

  Scenario Outline: What is left at the end of the file without a closing is incomplete
    When I split the CQL text "<text>"
    Then statement <n> is incomplete

    Examples:
      | text                                         | n |
      | SELECT 1; SELECT 2                           | 2 |
      | SELECT 1; SELECT 'never closed                | 2 |
      | SELECT 1; SELECT "never closed                | 2 |
      | SELECT 1; CREATE FUNCTION f() AS $$ body      | 2 |
      | SELECT 1; SELECT /* never closed              | 2 |
      | BEGIN BATCH INSERT INTO t (a) VALUES (1);     | 1 |

  Scenario: Statements are numbered by the line they start on
    When I split the CQL text "\n-- c\nSELECT 1;\n\n/* a\nb */ SELECT 2;\nSELECT\n3;"
    Then there are 3 statements
    And statement 1 starts on line 3
    And statement 2 starts on line 6
    And statement 3 starts on line 7

  Scenario: A file with too many statements is refused
    Given the file run holds at most 3 statements
    When I split the CQL text "SELECT 1;SELECT 1;SELECT 1;SELECT 1;"
    Then the split fails with too many statements

  Scenario: A statement that is too long is refused
    Given a statement of a file run is at most 50 bytes
    When I split the CQL text "SELECT 'xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx';"
    Then the split fails with a statement that is too long

  Scenario: A file is read through a grant of the open dialog
    Given an empty workbench folder
    And a COPY cluster with the table "shop.items" with the columns:
      | name | type | kind          |
      | id   | uuid | partition_key |
    And the outside file "run.cql" holds:
      """
      -- three statements
      USE shop;
      CREATE TABLE IF NOT EXISTS shop.extra (id int PRIMARY KEY, note text);
      INSERT INTO shop.extra (id, note) VALUES (1, 'semi;colon');
      """
    And the user will choose the outside file "run.cql"
    When I read the CQL file "run.cql" through a grant
    Then reading the file gives 3 statements
    And statement 3 is "INSERT INTO shop.extra (id, note) VALUES (1, 'semi;colon')"
    And the grant is used up

  Scenario Outline: A file that cannot be used is refused with a fixed text
    Given an empty workbench folder
    And a COPY cluster with the table "shop.items" with the columns:
      | name | type | kind          |
      | id   | uuid | partition_key |
    And the CQL file size limit is 100 bytes
    And the file run holds at most 2 statements
    And the outside file "run.cql" holds:
      """
      <content>
      """
    And the user will choose the outside file "run.cql"
    When I read the CQL file "run.cql" through a grant
    Then reading the file fails saying "<reason>"

    Examples:
      | content                                                                                          | reason                    |
      | SELECT 1; SELECT 2; SELECT 3;                                                                    | more than 2 statements    |
      | SELECT '0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789'; | size limit |
