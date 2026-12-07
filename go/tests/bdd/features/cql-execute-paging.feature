# A statement returns its first page. When more rows exist the page carries an
# opaque cursor; the position in the result stays inside the service. A cursor
# is good for one NextPage call.
Feature: Executing statements and paging through results
  As a workbench user
  I want to read a large result page by page
  So that I never load more rows than I can show

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"
    And I connect

  Scenario: A result that fits one page has no cursor
    Given the statement "SELECT * FROM small" returns 3 rows
    When I execute "SELECT * FROM small"
    Then I receive 3 rows
    And no cursor is returned

  Scenario: A statement with no rows returns an empty page
    Given the statement "SELECT * FROM empty" returns 0 rows
    When I execute "SELECT * FROM empty"
    Then I receive 0 rows
    And no cursor is returned

  Scenario: The first page holds 100 rows unless a page size is asked for
    Given the statement "SELECT * FROM big" returns 250 rows
    When I execute "SELECT * FROM big"
    Then I receive 100 rows
    And a cursor for the next page is returned

  Scenario: The page size of the request is honoured
    Given the statement "SELECT * FROM big" returns 250 rows
    And statements are run with page size 40
    When I execute "SELECT * FROM big"
    Then I receive 40 rows
    And a cursor for the next page is returned

  Scenario: Following the cursors returns every row once and in order
    Given the statement "SELECT * FROM big" returns 250 rows
    When I execute "SELECT * FROM big"
    And I fetch every remaining page
    Then the operation succeeds
    And I have received 250 rows in total, numbered from 0 without gaps or repeats
    And no cursor is returned

  Scenario: The last page of a result that is an exact multiple of the page size has no cursor
    Given the statement "SELECT * FROM big" returns 200 rows
    When I execute "SELECT * FROM big"
    And I fetch the next page
    Then I receive 100 rows
    And no cursor is returned

  Scenario: A cursor can be used only once
    Given the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big"
    And I fetch the next page
    When I fetch the page after cursor number 1
    Then the operation fails with a cql unknown session error

  Scenario: A cursor is restored when the page could not be read
    Given the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big"
    And the cluster loses the connection on the next page request
    When I fetch the next page
    Then the operation fails with a cql request failed error
    When I fetch the page after cursor number 1
    Then I receive 100 rows
    And a cursor for the next page is returned

  Scenario: A cursor is restored when the server refused the page
    Given the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big"
    And the cluster refuses the next page request with code 4096 and the message "page state expired"
    When I fetch the next page
    Then the operation succeeds
    And the result carries the statement error code 4096 and the message "page state expired"
    When I fetch the page after cursor number 1
    Then I receive 100 rows

  Scenario: A cursor is restored when the session was busy
    Given the statement "SELECT * FROM big" returns 250 rows
    And the statement "SELECT * FROM slow" never finishes until released
    And I execute "SELECT * FROM big"
    And I start executing "SELECT * FROM slow" and wait until the cluster is working on it
    When I fetch the page after cursor number 1
    Then the operation fails with a cql busy error
    When I release the running statement
    And the running statement completes with 0 rows
    And I fetch the page after cursor number 1
    Then I receive 100 rows

  Scenario: A cursor that was never issued is refused
    When I fetch the page after the cursor "0123456789abcdef"
    Then the operation fails with a cql unknown session error

  Scenario Outline: A cursor that is not a plain ID is rejected
    When I fetch the page after the cursor "<cursor>"
    Then the operation fails with a cql invalid request error

    Examples:
      | cursor |
      |        |
      | a/b    |
      | a:b    |

  Scenario: A cursor belongs to the session that issued it
    Given the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big"
    And I connect
    When I fetch the page after cursor number 1
    Then the operation fails with a cql unknown session error

  Scenario: A session keeps at most 8 cursors and drops the oldest first
    Given the statement "SELECT * FROM big" returns 250 rows
    When I execute "SELECT * FROM big" 9 times
    And I fetch the page after cursor number 1
    Then the operation fails with a cql unknown session error
    When I fetch the page after cursor number 2
    Then I receive 100 rows
    When I fetch the page after cursor number 9
    Then I receive 100 rows

  Scenario: Following a cursor replaces it with the next one and evicts nothing
    Given the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big" 8 times
    When I fetch the page after cursor number 1
    And I fetch the page after cursor number 2
    Then I receive 100 rows

  Scenario: The page state never reaches the web view
    Given the statement "SELECT * FROM big" returns 250 rows
    When I execute "SELECT * FROM big"
    And I fetch the next page
    Then nothing returned to the web view mentions "page-state"
