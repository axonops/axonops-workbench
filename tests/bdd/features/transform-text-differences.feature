# The cqlsh metadata check compares the text a connection had with the text it
# has now, line by line, and reports the lines that changed and the lines that
# were added. The comparison ignores all white space.
#
# Edge cases pinned here come from the Electron app: white space (including
# non-breaking and zero-width no-break spaces) never counts, only new lines at
# the end are additions, and old lines that vanished from the end are not
# reported. The same inputs are also checked against the real npm diff library
# by the package's own golden test (transform/testdata).
#
# Isolation: pure computation, nothing is persisted, so no teardown is needed.
# Safe to run in parallel.
Feature: Detecting differences between two texts
  As a workbench user
  I want to know which lines of a connection's metadata changed
  So that I can decide whether to refresh what I have saved

  Background:
    Given a transform service

  Scenario: A changed line is reported with its number and the text it had
    When I compare the old text "host = a\nport = 9042" with the new text "host = a\nport = 9043"
    Then the operation succeeds
    And the differences are:
      | number | type   | content    |
      | 1      | CHANGE | port=9042  |

  Scenario: Lines added at the end are reported in order, after the changes
    When I compare the old text "a\nb" with the new text "a\nB\nc\n  d  "
    Then the differences are:
      | number | type   | content |
      | 1      | CHANGE | b       |
      | 2      | ADD    | c       |
      | 3      | ADD    | d       |

  Scenario: White space never makes a difference
    When I compare the old text "key =\tvalue" with the new text "  key=value  "
    Then there are no differences

  Scenario Outline: Unusual white space is ignored the way the Electron app ignored it
    When I compare the old text "ab" with the new text "<new>"
    Then there are no differences

    # The invisible Unicode characters in these rows (BOM, ZWSP, U+180E, NBSP)
    # are deliberate. Do not normalise or strip them.
    Examples:
      | new         |
      | a b    |
      | a﻿b    |
      | a b    |
      | a b    |
      | a\tb       |

  Scenario Outline: Characters that only look like white space are real differences
    When I compare the old text "ab" with the new text "<new>"
    Then the differences are:
      | number | type   | content |
      | 0      | CHANGE | ab      |

    # The invisible Unicode characters in these rows (BOM, ZWSP, U+180E, NBSP)
    # are deliberate. Do not normalise or strip them.
    Examples:
      | new         |
      | a\u0085b    |
      | a​b    |
      | a᠎b    |

  Scenario: Lines missing from the end of the new text are not reported
    When I compare the old text "a\nb\nc" with the new text "a"
    Then there are no differences

  Scenario: Identical texts have no differences, and the web view gets an empty list
    When I compare the old text "same\ntext" with the new text "same\ntext"
    Then the operation succeeds
    And the differences are sent to the web view as an empty list

  Scenario: Empty texts have no differences
    When I compare the old text "" with the new text ""
    Then there are no differences

  Scenario: A text over the size limit is refused
    Given transform texts are limited to 10 bytes
    When I compare an old text of 11 bytes with a new text of 1 bytes
    Then the operation fails with a transform too large error

  Scenario: A text at the size limit is accepted
    Given transform texts are limited to 10 bytes
    When I compare an old text of 10 bytes with a new text of 10 bytes
    Then the operation succeeds
    And the differences are:
      | number | type   | content    |
      | 0      | CHANGE | aaaaaaaaaa |

  Scenario: A call whose context is already cancelled does no work
    Given the transform call is cancelled before it starts
    When I compare the old text "a" with the new text "b"
    Then the operation fails with a cancelled error
