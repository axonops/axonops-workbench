# The per-session log file. Each session gets its own file; the type of an
# entry (info, error, ...) is only a label, there is no level filtering.
#
# Isolation: each scenario logs below its own temporary folder, removed by the
# After hook. The clock is pinned to 2024-01-02 03:04:05.007 UTC and log times
# default to UTC, so no scenario depends on the host time zone or wall clock.
# Safe to run in parallel.
#
# Compatibility quirks kept from the previous (Electron) release and asserted
# on purpose: the date part of a timestamp is always UTC while the time part
# is local, and milliseconds are not zero padded (".7" means 7 ms).
Feature: Session logging
  As a workbench user
  I want a log file for each session
  So that I can diagnose problems after the fact

  Background:
    Given an empty workbench folder

  Scenario: Entries are written to the session file in order
    When I start session "s1"
    And I log "first" as "info"
    And I log "second" as "error"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] first
      [02-01-2024 03:04:05.7 ERROR] second
      """

  Scenario: Entries logged before the session starts are written first, in order
    When I log "queued one" as "info"
    And I log "queued two" as "process"
    And I start session "s1"
    And I log "live" as "info"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] queued one
      [02-01-2024 03:04:05.7 PROCESS] queued two
      [02-01-2024 03:04:05.7 INFO] live
      """

  Scenario: Queued entries keep the time they were logged, not the time of the flush
    When I log "late night" as "info" at "2023-12-31T23:59:59.5Z"
    And I start session "s1"
    Then the current session log contains exactly these lines:
      """
      [31-12-2023 23:59:59.500 INFO] late night
      """

  Scenario Outline: The entry type is shown in capitals
    When I start session "s1"
    And I log "hello" as "<type>"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 <label>] hello
      """

    Examples:
      | type    | label   |
      | info    | INFO    |
      | error   | ERROR   |
      | Process | PROCESS |
      | MiXeD   | MIXED   |

  Scenario: An entry without a type is logged as INFO
    When I start session "s1"
    And I log "no type given" as ""
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] no type given
      """

  Scenario: A queued entry without a type is logged as INFO
    When I log "no type given" as ""
    And I start session "s1"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] no type given
      """

  Scenario: Milliseconds are not zero padded
    Given the clock reads "2024-05-06T07:08:09Z"
    When I start session "s1"
    And I log "on the second" as "info"
    Then the current session log contains exactly these lines:
      """
      [06-05-2024 07:08:09.0 INFO] on the second
      """

  Scenario: The time of day follows the configured zone while the date stays in UTC
    Given log times are shown in UTC-5
    When I start session "s1"
    And I log "evening" as "info"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 22:04:05.7 INFO] evening
      """

  Scenario: An entry may be empty or span only spaces
    When I start session "s1"
    And I log "" as "info"
    And I log "   " as "info"
    Then the current session log has 2 lines

  Scenario: The log folder is created when it does not exist
    Given the log folder does not exist yet
    When I start session "s1"
    Then the log folder exists
    And the current session log has 0 lines

  Scenario: Session information is empty until a session starts
    Then the session information names the log folder
    And the session information names no session file

  Scenario: The session file name carries the session id
    When I start session "abc123"
    Then the session information names a file ending with "-abc123.log"

  Scenario Outline: A session id that is unsafe in a file name is rejected
    When I start session "<id>"
    Then the operation fails with an invalid session error
    And the session information names no session file

    Examples:
      | id              |
      | ../escape       |
      | a/b/c           |
      | back\slash      |
      | what?*          |
      | ...             |
      | has space       |
      | café            |

  Scenario: A session id of 64 characters is accepted and 65 is not
    When I start session "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    Then the operation succeeds
    When I start session "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    Then the operation fails with an invalid session error

  Scenario: A session cannot start without an id
    When I start session ""
    Then the operation fails with an invalid session error
    And the session information names no session file

  Scenario: Entries logged before a rejected start are kept for the next valid one
    When I log "waiting" as "info"
    And I start session ""
    And I start session "s1"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] waiting
      """

  Scenario: Entries logged before the session starts are capped at 10000, oldest dropped first
    When I log 10005 numbered messages before the session starts
    And I start session "s1"
    Then the current session log has 10000 lines
    And the first line of the current session log ends with "message 6"
    And the last line of the current session log ends with "message 10005"

  Scenario: Starting another session switches to a new file and keeps the old one
    When I start session "first"
    And I log "in the first" as "info"
    And I start session "second"
    And I log "in the second" as "info"
    Then there are 2 session log files
    And the log of session 1 contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] in the first
      """
    And the log of session 2 contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] in the second
      """

  Scenario: Entries logged before a restart are not repeated in the new session
    When I log "queued" as "info"
    And I start session "first"
    And I start session "second"
    Then the log of session 1 contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] queued
      """
    And the log of session 2 has 0 lines

  Scenario: A log file removed while the application runs is recreated
    When I start session "s1"
    And I log "before" as "info"
    And the session file is deleted
    And I log "after" as "info"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] after
      """

  Scenario: A log folder that cannot be created is reported
    Given the log folder cannot be created
    When I start session "s1"
    Then the operation fails
    And the session information names no session file

  Scenario: Logging keeps working in memory while the folder is unavailable and recovers
    Given the log folder cannot be created
    When I log "kept" as "info"
    And I start session "s1"
    Then the operation fails
    When the log folder becomes available
    And I start session "s1"
    Then the operation succeeds
    And the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] kept
      """

  Scenario: A cancelled request is not logged
    When I start session "s1"
    And I log "ignored" as "info" after the request was cancelled
    Then the operation fails with a cancelled error
    And the current session log has 0 lines

  Scenario Outline: The log folder depends on the platform and the kind of build
    When the log folder is resolved for <platform> in a <build> build
    Then the log folder is "<folder>"

    Examples:
      | platform | build       | folder                                      |
      | linux    | packaged    | /home/testuser/.config/AxonOps Workbench/logs    |
      | windows  | packaged    | /home/testuser/.config/AxonOps Workbench/logs    |
      | darwin   | packaged    | /home/testuser/Library/Logs/AxonOps Workbench    |
      | linux    | development | /opt/workbench/data/logging                 |
      | darwin   | development | /opt/workbench/data/logging                 |

  Scenario: Starting a session with the same id and moment never overwrites the earlier file
    Given an earlier log file named "2024-01-02_030405.7-s1.log" holds "precious"
    When I start session "s1"
    And I log "new" as "info"
    Then the log file "2024-01-02_030405.7-s1.log" still holds "precious"
    And the session information names a file ending with "-s1-1.log"
    And there are 2 session log files

  Scenario: A session file name that is already a symlink is not followed
    Given a symlink named "2024-01-02_030405.7-s1.log" in the log folder points at a file holding "keep"
    When I start session "s1"
    And I log "hello" as "info"
    Then the file behind the symlink still holds "keep"
    And there are 2 session log files

  Scenario: Log folder and session file are private to the owner
    When I start session "s1"
    And I log "x" as "info"
    Then the log folder and the session file are private to the owner

  Scenario Outline: A message cannot break out of its own line
    When the renderer starts session "s1"
    And the renderer logs a message with a <trick> as "info"
    Then the current session log has 1 line

    Examples:
      | trick           |
      | line feed       |
      | carriage return |
      | forged entry    |
      | terminal escape |
      | line separator  |

  Scenario: Control characters are shown as escapes
    When I start session "s1"
    And I log "ok" as "info"
    And the renderer logs a message with a forged entry as "info"
    Then the last line of the current session log ends with "forged"
    And the current session log has 2 lines

  Scenario: A very long message is shortened
    When the renderer starts session "s1"
    And the renderer logs a message of 20000 characters as "info"
    Then the current session log has 1 line
    And the current session log is smaller than 8400 bytes
    And the last line of the current session log ends with "[truncated]"

  Scenario Outline: An entry type that is not a short plain label is rejected
    When the renderer starts session "s1"
    And the renderer logs "text" as "<type>"
    Then the operation fails with an invalid session error
    And the current session log has 0 lines

    Examples:
      | type                                |
      | in fo                               |
      | info]\ \[x                         |
      | a:b                                 |
      | ../x                                |
      | aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa   |

  Scenario: The web view cannot back-date an entry
    When the renderer starts session "s1"
    And the renderer logs "now" as "info" claiming it happened at "1999-12-31T23:59:59Z"
    Then the current session log contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] now
      """

  Scenario: The web view learns the session file name but not the log folder
    When the renderer starts session "s1"
    Then the renderer asks for session information and sees only the file name

  Scenario: The web view can start only one session
    When the renderer starts session "s1"
    And the renderer starts session "s2"
    Then the operation fails with an invalid session error
    And there are 1 session log files
    And the session information names a file ending with "-s1.log"

  Scenario: Errors for the web view do not show the log folder
    Given the log folder cannot be created
    When the renderer starts session "s1"
    Then the operation fails with an io error
    And the error message does not mention the workbench folder

  Scenario: A session stops growing at its size limit and says so once
    Given session logs are limited to 300 bytes
    When I start session "s1"
    And I log 40 numbered messages
    Then the log mentions the size limit once
    And the current session log is smaller than 600 bytes

  Scenario: A new session starts with a fresh size budget
    Given session logs are limited to 300 bytes
    When I start session "s1"
    And I log 40 numbered messages
    And I start session "s2"
    And I log "fresh" as "info"
    Then the log of session 2 contains exactly these lines:
      """
      [02-01-2024 03:04:05.7 INFO] fresh
      """
