# A grant is the web view's only handle on a file the user picked. It is
# opaque, works once, expires, and is bound to the one file or folder that was
# picked, whatever happens to that path afterwards. A token that was forged,
# already used, expired or issued for another purpose is refused with one and
# the same error, so the cases cannot be told apart.
#
# Time is controlled: the service runs on a scripted clock that only moves when
# a step says so. Isolation: each scenario works below its own temporary folder
# (see files-roots.feature); the user's picks come from a scripted dialog.
# Safe to run in parallel.
Feature: Grant lifecycle
  As a workbench user
  I want a picked file to be usable once, briefly, and only as intended
  So that a compromised web view cannot reuse or invent access to my files

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And the outside folder holds a file "key.pem" containing "PRIVATE"
    And the "workspaces" root holds a file "seed.txt" containing "seed"

  Scenario: A grant reads the picked file once
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    When I read the granted file as text
    Then the operation succeeds
    And the text read is "PRIVATE"

  Scenario: A grant read as bytes returns the same content
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    When I read the granted file as bytes
    Then the bytes read are 80 82 73 86 65 84 69

  Scenario: A used grant is refused the second time
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    And I read the granted file as text
    When I read the granted file as text
    Then the operation fails with an invalid grant error
    And the error is a bare sentinel
    And no content is returned

  Scenario Outline: A forged token is refused by every grant operation and does not harm the real one
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    When I present a forged token that is <forgery> to every grant operation
    Then the operation fails with an invalid grant error
    When I read the granted file as text
    Then the operation succeeds
    And the text read is "PRIVATE"

    Examples:
      | forgery                                   |
      | an empty string                           |
      | a short string                            |
      | the path of the picked file               |
      | 64 zeros                                  |
      | a real token with its last digit cut      |
      | a real token with a digit added           |
      | a real token in capitals                  |
      | a real token with a leading space         |

  Scenario Outline: A grant lives for its lifetime and not a moment longer
    Given a grant lives for 1m
    And the user will pick the outside file "key.pem"
    And I choose to open a file
    And <seconds> seconds pass
    When I read the granted file as text
    Then the operation <outcome>

    Examples:
      | seconds | outcome                              |
      | 59      | succeeds                             |
      | 60      | fails with an invalid grant error    |
      | 120     | fails with an invalid grant error    |

  Scenario: Expired grants make room for new ones
    Given at most 2 grants may be outstanding
    And a grant lives for 1m
    And the user will pick the outside file "key.pem"
    And the user will pick the outside file "key.pem"
    And the user will pick the outside file "key.pem"
    And the user will pick the outside file "key.pem"
    And I choose to open a file
    And I choose to open a file
    When I choose to open a file
    Then the operation fails with a too many entries error
    When 120 seconds pass
    And I choose to open a file
    Then the operation succeeds
    And I receive 1 grant

  Scenario Outline: A grant cannot be used for a purpose other than the one it was issued for
    Given the outside folder holds a file "a.txt" containing "a"
    And the user will pick the outside file "<picked>"
    And I <dialog>
    When I use the granted token to "<misuse>"
    Then the operation fails with an invalid grant error
    And the outside folder has a file "a.txt" containing "a"
    And the "workspaces" root has no entry "imported.txt"
    And the "workspaces" root has no entry "imported"

    Examples:
      | picked | dialog                   | misuse                |
      | a.txt  | choose to open a file    | write to it           |
      | a.txt  | choose to open a file    | import it as a folder |
      | a.txt  | choose to open a file    | export a file to it   |
      | a.txt  | choose to open a file    | export a tree into it |
      | new.txt| choose where to save a file | read it            |
      | new.txt| choose where to save a file | import it as a file |
      | .      | choose a folder          | read it               |
      | .      | choose a folder          | write to it           |
      | .      | choose a folder          | import it as a file   |
      | .      | choose a folder          | export a file to it   |

  Scenario: A token used for the wrong purpose is used up
    Given the outside folder holds a file "a.txt" containing "a"
    And the user will pick the outside file "a.txt"
    And I choose to open a file
    And I use the granted token to "write to it"
    When I use the granted token for its own purpose
    Then the operation fails with an invalid grant error
    And the outside folder has a file "a.txt" containing "a"

  Scenario: A grant is used up even when the use fails
    Given files are limited to 4 bytes
    And the outside folder holds a file "big.txt" of 5 bytes
    And the user will pick the outside file "big.txt"
    And I choose to open a file
    When I read the granted file as text
    Then the operation fails with a too large error
    When I read the granted file as text
    Then the operation fails with an invalid grant error

  Scenario: Only one of many simultaneous callers can use a grant
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    When 16 callers read the granted file at the same moment
    Then exactly one caller got the content and 15 were refused as invalid grants

  Scenario: A cancelled request keeps the grant for later
    Given the user will pick the outside file "key.pem"
    And I choose to open a file
    And the caller's request is cancelled
    When I read the granted file as text
    Then the operation fails with a cancelled error
    And no content is returned
    When the caller's request is live again
    And I read the granted file as text
    Then the operation succeeds
    And the text read is "PRIVATE"

  Scenario: A picked file swapped for a link is refused and its target is not read
    Given the outside folder holds a file "secret.txt" containing "top secret"
    And the user will pick the outside file "key.pem"
    And I choose to open a file
    And the outside file "key.pem" is replaced by a link to the outside file "secret.txt"
    When I read the granted file as text
    Then the operation fails with a not a regular file error
    And no content is returned

  Scenario: A link picked in the dialog is followed once, when picked
    Given the outside folder holds a link "shortcut.pem" pointing at the outside file "key.pem"
    And the user will pick the outside file "shortcut.pem"
    When I choose to open a file
    Then the grant is an openFile grant named "key.pem"
    When I read the granted file as text
    Then the text read is "PRIVATE"

  Scenario: A link cannot be picked as the place to save
    Given the outside folder holds a link "shortcut.json" pointing at the outside file "key.pem"
    And the user will pick the outside file "shortcut.json"
    When I choose where to save a file
    Then the operation fails with a dialog unavailable error
    And I receive no grants
    And the outside folder has a file "key.pem" containing "PRIVATE"

  Scenario: A save location swapped for a link is refused and its target is untouched
    Given the outside folder holds a file "secret.txt" containing "top secret"
    And the user will pick the outside file "later.txt"
    And I choose where to save a file
    And the outside file "later.txt" is replaced by a link to the outside file "secret.txt"
    When I write "overwritten" to the granted file
    Then the operation fails with a not a regular file error
    And the outside folder has a file "secret.txt" containing "top secret"
