# Every call is bounded so that one request cannot exhaust memory, disk or
# time. A cap is accepted exactly at its value and refused one byte or entry
# beyond; a refusal never leaves a partial result.
#
# The caps are configured per scenario through the service options, with small
# values so the scenarios stay fast. Isolation: each scenario works below its
# own temporary folder (see files-roots.feature). Safe to run in parallel.
#
# Tree removal has its own, much larger caps: it is a work budget per call, not
# a refusal. A tree over the budget is deleted over several calls, each one
# continuing where the last stopped.
Feature: Size and count limits
  As a workbench user
  I want every file operation bounded
  So that a runaway or hostile request cannot fill the disk or the memory

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario Outline: Reading is limited to the file size cap
    Given files are limited to 10 bytes
    And the "workspaces" root holds a file "f.txt" of <size> bytes
    When I read "f.txt" from the "workspaces" root
    Then the operation <outcome>

    Examples:
      | size | outcome                               |
      | 0    | succeeds                              |
      | 10   | succeeds                              |
      | 11   | fails with a too large error          |

  Scenario Outline: Writing is limited to the file size cap and refused before anything is stored
    Given files are limited to 4 bytes
    And the "workspaces" root holds a file "other.txt" containing "x"
    When I write a text of <size> bytes to "big.txt" in the "workspaces" root
    Then the operation <outcome>
    And the folder "." of the "workspaces" root holds exactly "<files>"

    Examples:
      | size | outcome                      | files          |
      | 4    | succeeds                     | big.txt, other.txt |
      | 5    | fails with a too large error | other.txt      |

  Scenario: An append may not grow a file past the cap
    Given files are limited to 8 bytes
    When I append "abc" to "log.txt" in the "workspaces" root
    And I append "def" to "log.txt" in the "workspaces" root
    Then the operation succeeds
    When I append "ghi" to "log.txt" in the "workspaces" root
    Then the operation fails with a too large error
    And the "workspaces" root has a file "log.txt" containing "abcdef"

  Scenario: An append bigger than the cap is refused outright
    Given files are limited to 8 bytes
    When I append a text of 9 bytes to "log.txt" in the "workspaces" root
    Then the operation fails with a too large error
    And the "workspaces" root has no entry "log.txt"

  Scenario Outline: A single file copy is limited to the copy cap
    Given copies are limited to 10 bytes
    And the "workspaces" root holds a file "src.bin" of <size> bytes
    When I copy "src.bin" to "dst.bin" in the "workspaces" root
    Then the operation <outcome>
    And the "workspaces" root <destination> "dst.bin"

    Examples:
      | size | outcome                      | destination |
      | 10   | succeeds                     | has an entry |
      | 11   | fails with a too large error | has no entry |

  Scenario: A tree copy is limited by the total of its files and leaves nothing behind
    Given copies are limited to 10 bytes
    And the "workspaces" root holds a file "big/a" of 6 bytes
    And the "workspaces" root holds a file "big/b" of 6 bytes
    When I copy "big" to "big2" in the "workspaces" root
    Then the operation fails with a too large error
    And the "workspaces" root has no entry "big2"

  Scenario Outline: A tree copy is limited to the entry cap and leaves nothing behind
    Given copies are limited to 4 entries
    And the "workspaces" root holds a folder "many" with <files> files
    When I copy "many" to "many2" in the "workspaces" root
    Then the operation <outcome>
    And the "workspaces" root <destination> "many2"

    Examples:
      | files | outcome                          | destination |
      | 3     | succeeds                         | has an entry |
      | 5     | fails with a too many entries error | has no entry |

  Scenario: A tree copy within the nesting cap succeeds
    Given folder nesting is limited to 3 levels
    And the "workspaces" root holds a file "shallow/a/leaf.txt" containing "x"
    When I copy "shallow" to "shallow2" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "shallow2/a/leaf.txt" containing "x"

  Scenario: A copy of a tree nested too deeply leaves nothing behind
    Given folder nesting is limited to 3 levels
    And the "workspaces" root holds a file "deep/a/b/c/d/leaf.txt" containing "x"
    When I copy "deep" to "deep2" in the "workspaces" root
    Then the operation fails with a too many entries error
    And the "workspaces" root has no entry "deep2"

  Scenario: A tree removal is not held to the copy entry cap
    Given copies are limited to 5 entries
    And the "workspaces" root holds a folder "many" with 12 files
    When I remove the tree "many" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "many"

  Scenario: A tree of more than 10000 entries is removed in one call
    Given the "workspaces" root holds a folder "big" with 10001 files
    When I remove the tree "big" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "big"

  Scenario: A tree removal over its work budget stops and a retry continues
    Given tree removals delete at most 5 entries per call
    And the "workspaces" root holds a folder "many" with 12 files
    When I remove the tree "many" from the "workspaces" root
    Then the operation fails with a too many entries error
    And the folder "many" of the "workspaces" root holds 7 entries
    When I remove the tree "many" from the "workspaces" root
    Then the operation fails with a too many entries error
    And the folder "many" of the "workspaces" root holds 2 entries
    When I remove the tree "many" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "many"

  Scenario: A tree removal is not held to the copy nesting cap
    Given folder nesting is limited to 3 levels
    And the "workspaces" root holds a file "deep/a/b/c/d/leaf.txt" containing "x"
    When I remove the tree "deep" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "deep"

  Scenario: A tree removal nested beyond its own depth cap stops below the cap
    Given tree removals may nest at most 3 levels
    And the "workspaces" root holds a file "deep/a/b/c/d/leaf.txt" containing "x"
    When I remove the tree "deep" from the "workspaces" root
    Then the operation fails with a too many entries error
    And the "workspaces" root has a file "deep/a/b/c/d/leaf.txt" containing "x"

  Scenario Outline: A listing over the cap fails instead of being cut short
    Given listings are limited to 3 entries
    And the "workspaces" root holds a folder "d" with <files> files
    When I list "d" in the "workspaces" root
    Then the operation <outcome>
    And the listing is exactly "<names>"

    Examples:
      | files | outcome                             | names         |
      | 3     | succeeds                            | f00, f01, f02 |
      | 4     | fails with a too many entries error |               |
