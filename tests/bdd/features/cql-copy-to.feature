# COPY table TO a file is run by Go on top of the session's own reads. The file
# is only ever one the user chose in a save dialog: the statement names the
# grant of that choice, never a path. The file is written atomically and with
# mode 0600, so a run that fails or is stopped leaves nothing behind.
Feature: COPY TO writes a table to a CSV file
  As a workbench user
  I want to export a table to a CSV file from the table menu
  So that I can use its rows elsewhere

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
    And the table holds the rows:
      | id                                   | name              | n        | tags      | attrs      | ok       |
      | 11111111-2222-3333-4444-555555555555 | plain             | 1        | a\|b c    | x=1;y=2    | true     |
      | 22222222-2222-3333-4444-555555555555 | with,comma "q"    | <null>   |           | <null>     | false    |
      | 33333333-2222-3333-4444-555555555555 | two\nlines        | -7       | it's      | <null>     | <null>   |

  Scenario: Every column is written, with a header, in cqlsh's value formats
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id, name, n, tags, attrs, ok) TO FILE WITH HEADER = true"
    Then the COPY exported 3 rows
    And the outside file "out.csv" holds exactly:
      """
      id,name,n,tags,attrs,ok
      11111111-2222-3333-4444-555555555555,plain,1,"['a', 'b c']","{'x': 1, 'y': 2}",True
      22222222-2222-3333-4444-555555555555,"with,comma ""q""",null,[],null,False
      33333333-2222-3333-4444-555555555555,"two
      lines",-7,['it''s'],null,null
      """
    And the COPY message mentions "3 rows exported to 1 files"
    And no temporary file is left behind

  Scenario: Without a column list the columns are the key first, then the rest by name
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items TO FILE WITH HEADER = true AND MAXROWS = 1"
    Then the COPY exported 1 rows
    And the outside file "out.csv" holds exactly:
      """
      id,attrs,n,name,ok,tags
      11111111-2222-3333-4444-555555555555,"{'x': 1, 'y': 2}",1,plain,True,"['a', 'b c']"
      """

  Scenario: The file is created for its owner only
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id) TO FILE"
    Then the COPY succeeds
    And the outside file "out.csv" has the mode 0600

  Scenario: Only the named columns are written, in the order given, with the chosen options
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (n, name) TO FILE WITH DELIMITER = '|' AND NULLVAL = 'NIL' AND QUOTE = '~' AND CHUNKSIZE = 99"
    Then the COPY exported 3 rows
    And the outside file "out.csv" holds exactly:
      """
      1|plain
      NIL|with,comma "q"
      -7|~two
      lines~
      """

  Scenario: MAXROWS stops the export early
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (name) TO FILE WITH MAXROWS = 2"
    Then the COPY exported 2 rows

  Scenario: A large table is read page by page
    Given the table holds 35 rows of an id and a name
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id, name) TO FILE WITH PAGESIZE = 10"
    Then the COPY exported 38 rows

  Scenario: COPY TO STDOUT answers with the CSV text
    When I run the COPY "COPY shop.items (id, n) TO STDOUT"
    Then the COPY exported 3 rows
    And the COPY output is:
      """
      11111111-2222-3333-4444-555555555555,1
      22222222-2222-3333-4444-555555555555,null
      33333333-2222-3333-4444-555555555555,-7
      """

  Scenario: Output too large for the terminal is refused, not cut short
    Given the COPY terminal output limit is 100 bytes
    When I run the COPY "COPY shop.items TO STDOUT"
    Then the COPY fails saying "too large for the terminal"

  Scenario: A file that already existed and was picked in the save dialog is replaced
    Given the outside file "out.csv" holds:
      """
      old
      """
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (n) TO FILE"
    Then the COPY exported 3 rows
    And the outside file "out.csv" holds exactly:
      """
      1
      null
      -7
      """

  Scenario Outline: A statement that cannot be run is refused before the file's grant is used
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "<statement>"
    Then the COPY fails saying "<reason>"
    And no outside file "out.csv" exists
    And the grant is still good

    Examples:
      | statement                                                 | reason                          |
      | COPY shop.items (id, nope) TO FILE                        | the table has no column "nope"  |
      | COPY shop.items (id, id) TO FILE                          | names a column twice            |
      | COPY shop.missing TO FILE                                 | no columns to copy              |
      | COPY shop.items TO FILE WITH DATETIMEFORMAT = '%Y'        | DATETIMEFORMAT is not supported |
      | COPY shop.items TO FILE WITH HEADER = maybe               | value of HEADER is not valid    |
      | COPY shop.items TO FILE WITH DELIMITER = 'ab'             | value of DELIMITER is not valid |
      | COPY shop.items TO FILE WITH DELIMITER = '"'              | must be different               |
      | COPY shop.items TO FILE WITH PAGESIZE = 0                 | value of PAGESIZE is not valid  |
      | COPY shop.items TO FILE WITH MAXROWS = 1 AND MAXROWS = 2  | given twice                     |
      | COPY shop.items TO FILE extra                             | not valid                       |

  Scenario Outline: A file the user did not choose cannot be named
    When I run the COPY "<statement>"
    Then the COPY fails saying "COPY cannot name a file here"

    Examples:
      | statement                                         |
      | COPY shop.items TO '/home/someone/secret.csv'     |
      | COPY shop.items TO 'relative.csv'                 |
      | COPY shop.items TO 'grant:abc'                    |
      | COPY shop.items TO '../../etc/passwd'             |

  Scenario: The grant is used up by a run
    Given the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id) TO FILE"
    Then the grant is used up

  Scenario: A table with a type COPY does not read is refused unless the columns are named
    Given a COPY cluster with the table "shop.items" with the columns:
      | name | type    | kind          |
      | id   | uuid    | partition_key |
      | home | address | regular       |
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items TO FILE"
    Then the COPY fails saying "column "home" has a type that COPY does not support"
    And no outside file "out.csv" exists

  Scenario: Hitting the row limit is a failure and writes no file
    Given the COPY row limit is 2
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id) TO FILE"
    Then the COPY fails saying "row limit of 2 rows"
    And no outside file "out.csv" exists
    And no temporary file is left behind

  Scenario: Hitting the file size limit is a failure and writes no file
    Given the COPY file size limit is 60 bytes
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items TO FILE"
    Then the COPY fails saying "size limit"
    And no outside file "out.csv" exists
    And no temporary file is left behind

  Scenario: Stopping a run writes no file
    Given the table holds 35 rows of an id and a name
    And the COPY will be stopped after 3 statements
    And the user will save to the new outside file "out.csv"
    When I run the COPY "COPY shop.items (id, name) TO FILE WITH PAGESIZE = 5"
    Then the COPY was stopped
    And the COPY message mentions "no file was written"
    And no outside file "out.csv" exists
    And no temporary file is left behind
