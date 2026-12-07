# The IPC compatibility layer is one bound service in front of the Go services.
# What a window may ask of it is decided by the registry: a channel exists only
# when someone registered it, takes only the payload it declares, and answers
# within its own time limit. These scenarios use small test channels, so they
# do not depend on any real service, plus the application's real registry for
# the checks of what it is wired to.
#
# Isolation: every scenario builds its own registry in memory; nothing is
# written. No teardown needed. Scenarios are parallel-safe.
Feature: Channel registry of the IPC compatibility layer
  As a workbench maintainer
  I want every renderer channel to be explicit, bounded and checked
  So that a compromised web view can reach nothing that was not registered

  Background:
    Given a registry with an "echo" send channel and an "echo:invoke" invoke channel

  Scenario: A registered channel answers
    When the main window sends "echo" with the payload {"name":"a","n":2}
    Then the call succeeds
    And the caller receives the reply "echo:reply" with the text "main:a"

  Scenario: An invoke returns the handler's value
    When the main window invokes "echo:invoke" with the payload {"name":"a","n":2}
    Then the call succeeds
    And the returned value is {"name":"a","n":2}

  Scenario Outline: A channel nobody registered is refused
    When the main window <verb> "<channel>" with the payload {}
    Then the call is refused as an unknown channel

    Examples:
      | verb    | channel          |
      | sends   | no:such:channel  |
      | invokes | no:such:channel  |
      | sends   | echo:invoke      |
      | invokes | echo             |

  Scenario: A payload over the channel's limit is refused before the handler runs
    Given the "small" channel accepts at most 16 bytes
    When the main window sends "small" with a payload of 17 bytes
    Then the call is refused as too large
    And the handler of "small" was not called

  Scenario: A payload under the limit is accepted
    Given the "small" channel accepts at most 16 bytes
    When the main window sends "small" with the payload {"name":"abc"}
    Then the call succeeds
    And the handler of "small" was called once

  Scenario Outline: A payload that does not match the declared shape is refused
    When the main window sends "echo" with the payload <payload>
    Then the call is refused as an invalid payload
    And the refusal does not repeat the payload

    Examples:
      | payload                              |
      | {"name":"a","unexpected":true}       |
      | {"name":5}                           |
      | [1,2]                                |
      | {"name":"a"} {"name":"b"}            |
      | {"name":"s3cr3t-value"               |

  Scenario Outline: An absent payload is accepted
    When the main window sends "echo" with the payload <payload>
    Then the call succeeds

    Examples:
      | payload |
      | null    |
      | nothing |

  Scenario: A handler that does not finish in time is stopped
    Given the "slow" channel allows 1 millisecond and waits for its deadline
    When the main window invokes "slow" with the payload null
    Then the call is refused as timed out

  Scenario: A handler that ignores its deadline still reports a timeout
    Given the "late" channel allows 1 millisecond and returns a value after its deadline
    When the main window invokes "late" with the payload null
    Then the call is refused as timed out

  Scenario: A caller that gives up is not reported as a timeout
    Given the "slow" channel allows 1 minute and waits for its deadline
    When the main window invokes "slow" after cancelling the call with the payload null
    Then the call fails because it was cancelled

  Scenario Outline: A channel limited to one window refuses the others
    Given the "intro-only" channel may only be used by the "intro" window
    When the <window> window sends "intro-only" with the payload null
    Then the outcome for that window is <outcome>

    Examples:
      | window  | outcome                              |
      | intro   | allowed |
      | main    | refused |
      | unknown | refused |

  Scenario Outline: A channel open to any window is marked as such
    Given the "open" channel may be used by any window
    When the <window> window sends "open" with the payload null
    Then the call succeeds

    Examples:
      | window  |
      | main    |
      | intro   |
      | unknown |

  Scenario Outline: A channel that does not say which windows may call it is refused at registration
    When a channel is registered with <windows>
    Then the registry refuses the channel

    Examples:
      | windows                                |
      | no window                              |
      | an empty window name                   |
      | any window mixed with a named one      |

  Scenario: A handler that panics fails the call without the process or the panic text
    Given the "boom" channel panics with "s3cr3t-panic-text"
    When the main window invokes "boom" with the payload null
    Then the call is refused as failed
    And the refusal does not contain "s3cr3t-panic-text"

  Scenario: The web view can call exactly two methods of the layer
    Then the web view can call exactly these ipc methods:
      | Invoke |
      | Send   |
    And the bound ipc service embeds nothing

  Scenario: Every registered channel is wired to something that exists
    Given the application's registered channels
    Then every channel names a bound service method or host facility that exists
    And there is at least one channel

  Scenario: A target that names no method is reported
    Given a channel whose target is "logging.Service.Ad"
    Then the target check reports the channel

  Scenario: Every renderer channel is accounted for
    Given the application's registered channels
    Then every channel the sources use is implemented, answered, deferred or orphaned with a reason
