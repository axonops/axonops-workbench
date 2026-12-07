# COPY table FROM a file reads the CSV one record at a time, reads each field
# by the type of its column and sends the rows as INSERT statements built here,
# a few to a batch. Nothing in the file is sent as CQL text: a value that does
# not fit its type is a skipped row, and one that does is a quoted or numeric
# literal. The file is only ever one the user chose in an open dialog.
Feature: COPY FROM loads a CSV file into a table
  As a workbench user
  I want to import a CSV file into a table from the table menu
  So that I can load data I have in a file

  Background:
    Given an empty workbench folder
    And a COPY cluster with the table "shop.items" with the columns:
      | name  | type              | kind          |
      | id    | uuid              | partition_key |
      | name  | text              | regular       |
      | n     | int               | regular       |
      | tags  | list<text>        | regular       |
      | attrs | map<text, int>    | regular       |
      | ok    | boolean           | regular       |

  Scenario: Rows are read by type and sent as INSERT statements
    Given the outside file "in.csv" holds:
      """
      id,name,n,tags,attrs,ok
      11111111-2222-3333-4444-555555555555,plain,1,"['a', 'b c']","{'x': 1, 'y': 2}",True
      22222222-2222-3333-4444-555555555555,"with,comma ""q""",null,[],null,False
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name, n, tags, attrs, ok) FROM FILE WITH HEADER = true AND MAXBATCHSIZE = 1"
    Then the COPY imported 2 rows
    And the COPY skipped 0 rows
    And the cluster ran 2 INSERT statements
    And the cluster ran a statement holding:
      """
      INSERT INTO "shop"."items" ("id", "name", "n", "tags", "attrs", "ok") VALUES (11111111-2222-3333-4444-555555555555, 'plain', 1, ['a', 'b c'], {'x': 1, 'y': 2}, true)
      """
    And the cluster ran a statement holding:
      """
      VALUES (22222222-2222-3333-4444-555555555555, 'with,comma "q"', [], false)
      """
    And the COPY message mentions "2 rows imported from 1 files"

  Scenario: A null is left out of the INSERT so that no tombstone is written
    Given the outside file "in.csv" holds:
      """
      22222222-2222-3333-4444-555555555555,x,null,null,null,null
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name, n, tags, attrs, ok) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY imported 1 rows
    And the cluster ran a statement holding:
      """
      ("id", "name") VALUES (22222222-2222-3333-4444-555555555555, 'x')
      """

  Scenario: Rows are sent in batches of the chosen size and may be given a TTL
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,a
      11111111-2222-3333-4444-555555555555,b
      11111111-2222-3333-4444-555555555555,c
      11111111-2222-3333-4444-555555555555,d
      11111111-2222-3333-4444-555555555555,e
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 5 AND TTL = 60"
    Then the COPY imported 5 rows
    And the cluster ran a batch of 5 INSERT statements
    And the cluster ran a statement holding:
      """
      'e') USING TTL 60
      """

  Scenario: SKIPROWS and MAXROWS choose the rows, after the header
    Given the outside file "in.csv" holds:
      """
      id,name
      11111111-2222-3333-4444-555555555555,r1
      11111111-2222-3333-4444-555555555555,r2
      11111111-2222-3333-4444-555555555555,r3
      11111111-2222-3333-4444-555555555555,r4
      11111111-2222-3333-4444-555555555555,r5
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH HEADER = true AND SKIPROWS = 1 AND MAXROWS = 2 AND MAXBATCHSIZE = 1"
    Then the COPY imported 2 rows
    And the cluster ran a statement holding:
      """
      'r2')
      """
    And the cluster ran a statement holding:
      """
      'r3')
      """

  Scenario: Delimiter, quote and escape characters are the ones chosen
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555;|a;b|
      22222222-2222-3333-4444-555555555555;|say \|hi\| ||there|||
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH DELIMITER = ';' AND QUOTE = '|' AND ESCAPE = '\' AND MAXBATCHSIZE = 1"
    Then the COPY imported 2 rows
    And the cluster ran a statement holding:
      """
      'a;b')
      """
    And the cluster ran a statement holding:
      """
      'say |hi| |there|')
      """

  Scenario: Text that looks like CQL is data, never statements
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,"'); DROP KEYSPACE shop; --"
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY imported 1 rows
    And the cluster ran 1 INSERT statement
    And the cluster ran a statement holding:
      """
      VALUES (11111111-2222-3333-4444-555555555555, '''); DROP KEYSPACE shop; --')
      """

  Scenario Outline: A row that does not fit is skipped and counted, and the rest go on
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,first,1
      <bad row>
      22222222-2222-3333-4444-555555555555,last,2
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name, n) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY imported 2 rows
    And the COPY skipped 1 rows
    And the COPY message mentions "<reason>"
    And the COPY message does not mention "<secret>"

    Examples:
      | bad row                                         | reason                      | secret      |
      | not-a-uuid,x,3                                  | line 2                      | not-a-uuid  |
      | 33333333-2222-3333-4444-555555555555,x,12abc    | column "n"                  | 12abc       |
      | 33333333-2222-3333-4444-555555555555,x          | has 2 fields, expected 3    | 33333333    |
      | 33333333-2222-3333-4444-555555555555,x,3,extra  | has 4 fields, expected 3    | extra       |
      | ,x,3                                            | primary key and cannot be null | line 2 x |
      | 33333333-2222-3333-4444-555555555555,"x"y,3     | not valid CSV               | 33333333    |

  Scenario: A quote that is never closed ends the file at that row
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,first,1
      22222222-2222-3333-4444-555555555555,"never closed,2
      33333333-2222-3333-4444-555555555555,swallowed,3
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name, n) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY imported 1 rows
    And the COPY skipped 1 rows

  Scenario Outline: A file with no rows imports nothing
    Given the outside file "in.csv" holds:
      """
      <content>
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH HEADER = true"
    Then the COPY imported 0 rows
    And the cluster ran 0 INSERT statements

    Examples:
      | content |
      |         |
      | id,name |

  Scenario: A row too large for one statement is skipped, the rest go on
    Given the outside file "in.csv" holds a quoted field of 300000 bytes
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY imported 0 rows
    And the COPY skipped 1 rows
    And the COPY message mentions "too large to send as one statement"
    And the cluster ran 0 INSERT statements

  Scenario: A record over the limit stops the run, even when it is one open quote
    Given the COPY record limit is 1000 bytes
    And the outside file "in.csv" holds 5000 bytes of text
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE"
    Then the COPY fails saying "longer than 1000 bytes"
    And the cluster ran 0 INSERT statements

  Scenario: A huge field in a quoted record stops the run
    Given the COPY record limit is 1000 bytes
    And the outside file "in.csv" holds a quoted field of 5000 bytes
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE"
    Then the COPY fails saying "longer than 1000 bytes"
    And the cluster ran 0 INSERT statements

  Scenario: A file over the size limit is refused
    Given the COPY file size limit is 50 bytes
    And the outside file "in.csv" holds 500 bytes of text
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE"
    Then the COPY fails saying "size limit"

  Scenario: Hitting the row limit is a failure, not a short import
    Given the COPY row limit is 2
    And the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,a
      11111111-2222-3333-4444-555555555555,b
      11111111-2222-3333-4444-555555555555,c
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY fails saying "row limit of 2 rows"

  Scenario: Stopping a run keeps the rows already sent
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,a
      11111111-2222-3333-4444-555555555555,b
      11111111-2222-3333-4444-555555555555,c
      11111111-2222-3333-4444-555555555555,d
      11111111-2222-3333-4444-555555555555,e
      11111111-2222-3333-4444-555555555555,f
      """
    And the COPY will be stopped after 3 statements
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE WITH MAXBATCHSIZE = 1"
    Then the COPY was stopped
    And the COPY message mentions "COPY stopped after"

  Scenario Outline: A statement that cannot be run is refused before the file's grant is used
    Given the outside file "in.csv" holds:
      """
      x
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "<statement>"
    Then the COPY fails saying "<reason>"
    And the grant is still good
    And the cluster ran 0 INSERT statements

    Examples:
      | statement                                         | reason                                    |
      | COPY shop.items (name, n) FROM FILE               | every column of the primary key           |
      | COPY shop.items (id, nope) FROM FILE              | the table has no column "nope"            |
      | COPY shop.items FROM FILE WITH TTL = -1           | value of TTL is not valid                 |
      | COPY shop.items FROM FILE WITH ENCODING = 'latin1' | only the UTF-8 encoding                  |

  Scenario Outline: A file that is not chosen cannot be named, and STDIN is not offered
    When I run the COPY "<statement>"
    Then the COPY fails saying "<reason>"

    Examples:
      | statement                               | reason                        |
      | COPY shop.items FROM '/etc/passwd'      | COPY cannot name a file here  |
      | COPY shop.items FROM 'in.csv'           | COPY cannot name a file here  |
      | COPY shop.items FROM STDIN              | COPY FROM STDIN is not available |

  Scenario: A table with counters cannot be loaded
    Given a COPY cluster with the table "shop.items" with the columns:
      | name | type    | kind          |
      | id   | uuid    | partition_key |
      | hits | counter | regular       |
    And the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,1
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items FROM FILE"
    Then the COPY fails saying "counter"
    And the grant is still good

  Scenario: The grant is used up by a run
    Given the outside file "in.csv" holds:
      """
      11111111-2222-3333-4444-555555555555,a
      """
    And the user will choose the outside file "in.csv"
    When I run the COPY "COPY shop.items (id, name) FROM FILE"
    Then the grant is used up
