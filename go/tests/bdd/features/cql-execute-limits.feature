# Everything a statement can ask for or return is bounded: the size of the
# statement, the rows and encoded bytes of a page, the warnings and the time it
# may take. A result over a cap is refused whole, never truncated.
Feature: Limits on statements and results
  As a workbench maintainer
  I want every statement and result to be bounded
  So that one request cannot exhaust memory or hang the application

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"

  Scenario: A statement of 256 KiB is accepted
    Given I connect
    When I execute a statement described as "of 262144 bytes"
    Then the operation succeeds

  Scenario Outline: A statement that is too large or malformed is rejected
    Given I connect
    When I execute a statement described as "<statement>"
    Then the operation fails with a cql invalid request error

    Examples:
      | statement             |
      | of 262145 bytes       |
      | empty                 |
      | only blanks           |
      | containing a NUL byte |
      | not valid UTF-8       |

  Scenario Outline: A consistency level can be chosen for one statement
    Given I connect
    And statements are run at the consistency "<given>"
    When I execute "SELECT * FROM t"
    Then the operation succeeds
    And the cluster ran the statement at the consistency "<used>"

    Examples:
      | given        | used         |
      | quorum       | QUORUM       |
      | LOCAL_SERIAL | LOCAL_SERIAL |
      | SERIAL       | SERIAL       |
      | ONE          | ONE          |

  Scenario: Tracing is asked of the cluster when requested
    Given I connect
    And statements are run with tracing
    When I execute "SELECT * FROM t"
    Then the operation succeeds
    And the cluster traced the statement

  Scenario: A consistency level that does not exist is rejected
    Given I connect
    And statements are run at the consistency "banana"
    When I execute "SELECT * FROM t"
    Then the operation fails with a cql invalid request error

  Scenario Outline: A negative page size or timeout is rejected
    Given I connect
    And statements are run with <setting>
    When I execute "SELECT * FROM t"
    Then the operation fails with a cql invalid request error

    Examples:
      | setting                 |
      | page size -1            |
      | a timeout of -1 seconds |

  Scenario: A page size beyond the cap is lowered to the cap
    Given the statement "SELECT * FROM huge" returns 6000 rows
    And I connect
    And statements are run with page size 100000
    When I execute "SELECT * FROM huge"
    Then I receive 5000 rows
    And a cursor for the next page is returned

  Scenario: The default page size never exceeds a lowered cap
    Given a page may hold at most 5 rows
    And the statement "SELECT * FROM big" returns 12 rows
    And I connect
    When I execute "SELECT * FROM big"
    Then I receive 5 rows

  Scenario: A cluster that returns more rows than the cap is refused
    Given a page may hold at most 5 rows
    And the statement "SELECT * FROM big" returns 6 rows
    And the statement "SELECT * FROM big" returns all its rows whatever the page size
    And I connect
    When I execute "SELECT * FROM big"
    Then the operation fails with a cql result too large error

  Scenario: A page whose encoded rows fit the byte cap exactly is accepted
    Given a page may hold at most 18 bytes of rows
    And the statement "SELECT * FROM wide" returns 1 rows of 10 bytes of text each
    And I connect
    When I execute "SELECT * FROM wide"
    Then I receive 1 rows

  Scenario: A page whose encoded rows are one byte over the cap is refused
    Given a page may hold at most 17 bytes of rows
    And the statement "SELECT * FROM wide" returns 1 rows of 10 bytes of text each
    And I connect
    When I execute "SELECT * FROM wide"
    Then the operation fails with a cql result too large error

  Scenario: A smaller page size gets a wide result through
    Given a page may hold at most 100 bytes of rows
    And the statement "SELECT * FROM wide" returns 20 rows of 30 bytes of text each
    And I connect
    And statements are run with page size 2
    When I execute "SELECT * FROM wide"
    Then I receive 2 rows

  Scenario: A page that is too wide is refused whole
    Given a page may hold at most 100 bytes of rows
    And the statement "SELECT * FROM wide" returns 20 rows of 30 bytes of text each
    And I connect
    And statements are run with page size 50
    When I execute "SELECT * FROM wide"
    Then the operation fails with a cql result too large error

  Scenario: A page carries at most 16 warnings of 512 bytes
    Given the cluster adds 20 warnings of 600 bytes to every page
    And the statement "SELECT * FROM t" returns 1 rows
    And I connect
    When I execute "SELECT * FROM t"
    Then I receive 1 rows
    And the result carries 16 warnings of 512 bytes each

  Scenario: A statement that outlasts the default time is cut off
    Given statements may take at most 100 milliseconds by default
    And the statement "SELECT * FROM slow" never finishes until released
    And I connect
    When I execute "SELECT * FROM slow"
    Then the operation fails with a cql timeout error
    When I wait for the session to become idle
    And I execute "SELECT * FROM t"
    Then the operation succeeds

  Scenario: A timeout asked for beyond the maximum is lowered to it
    Given no call may take longer than 100 milliseconds
    And the statement "SELECT * FROM slow" never finishes until released
    And I connect
    And statements are run with a timeout of 3600 seconds
    When I execute "SELECT * FROM slow"
    Then the operation fails with a cql timeout error

  Scenario: A negative timeout on a next page request is rejected and keeps the cursor
    Given the statement "SELECT * FROM big" returns 250 rows
    And I connect
    And I execute "SELECT * FROM big"
    When I fetch the next page with a timeout of -1 seconds
    Then the operation fails with a cql invalid request error
    When I fetch the page after cursor number 1
    Then I receive 100 rows

  Scenario: A metadata request that outlasts its time is cut off
    Given metadata requests may take at most 100 milliseconds
    And the cluster never answers metadata requests
    And I connect
    When I list the keyspaces
    Then the operation fails with a cql timeout error
