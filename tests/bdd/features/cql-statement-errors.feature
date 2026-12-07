# A statement the server refuses (syntax error, unauthorized, unknown table) is
# an answer, not a failure of the service: the user needs its text to fix the
# statement, so it comes back as data with no Go error, capped in size.
Feature: Statement errors
  As a workbench user
  I want to read why Cassandra refused my statement
  So that I can fix it

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"
    And I connect

  Scenario: A refused statement returns the server's code and message as data
    Given the statement "SELEC * FROM t" is refused with code 8192 and the message "line 1:0 no viable alternative at input 'SELEC'"
    When I execute "SELEC * FROM t"
    Then the operation succeeds
    And the result carries the statement error code 8192 and the message "line 1:0 no viable alternative at input 'SELEC'"
    And the result carries no rows

  Scenario: A refused statement leaves the session usable
    Given the statement "SELEC * FROM t" is refused with code 8192 and the message "syntax error"
    And the statement "SELECT * FROM t" returns 2 rows
    And I execute "SELEC * FROM t"
    When I execute "SELECT * FROM t"
    Then I receive 2 rows

  Scenario: A message of 1024 bytes is kept whole
    Given the statement "SELEC" is refused with code 8192 and a message of 1024 "e" characters
    When I execute "SELEC"
    Then the statement error message is valid text of exactly 1024 bytes

  Scenario: A longer message is cut to 1024 bytes
    Given the statement "SELEC" is refused with code 8192 and a message of 3000 "e" characters
    When I execute "SELEC"
    Then the statement error message is valid text of exactly 1024 bytes

  Scenario: A message is never cut in the middle of a character
    Given the statement "SELEC" is refused with code 8192 and a message of 500 "€" characters
    When I execute "SELEC"
    Then the statement error message is valid text of exactly 1023 bytes

  Scenario: A page the web view could not read is reported as a failed request
    Given the statement "SELECT x FROM floats" returns a row holding NaN
    When I execute "SELECT x FROM floats"
    Then the operation fails with a cql request failed error
