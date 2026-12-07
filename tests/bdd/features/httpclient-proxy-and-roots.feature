# Every outbound HTTPS client (the update check, the Vault and OpenBao calls)
# is made by one shared constructor. It follows HTTP_PROXY, HTTPS_PROXY and
# NO_PROXY, trusts the system roots plus the bundle named by SSL_CERT_FILE or
# SSL_CERT_DIR, never skips certificate verification, and refuses an unusable
# bundle with a fixed answer that names no path.
#
# Isolation: each scenario has its own environment table, certificate
# authority and local servers, closed in the After hook. Nothing reads the
# process environment. Scenarios are parallel-safe.
Feature: Proxy and custom roots for outbound HTTPS
  As a workbench user behind a corporate network
  I want outbound HTTPS calls to use my proxy and my company's certificate authority
  So that the update check and Vault work without weakening verification

  Background:
    Given a private certificate authority and a server it signed

  Scenario: A server signed by an unknown authority is refused
    When a client is made with the environment:
      | name | value |
    And the client calls the server
    Then the outbound call fails

  Scenario: The bundle in SSL_CERT_FILE is trusted
    Given the authority is written to a bundle file
    When a client is made with the environment:
      | name          | value         |
      | SSL_CERT_FILE | {{bundle}}    |
    And the client calls the server
    Then the outbound call succeeds

  Scenario: The bundles of SSL_CERT_DIR are trusted
    Given the authority is written to a bundle folder with a file that is not a certificate
    When a client is made with the environment:
      | name         | value           |
      | SSL_CERT_DIR | {{bundle-dir}}  |
    And the client calls the server
    Then the outbound call succeeds

  Scenario: A server signed by another authority is still refused
    Given a second authority is written to a bundle file
    When a client is made with the environment:
      | name          | value      |
      | SSL_CERT_FILE | {{bundle}} |
    And the client calls the server
    Then the outbound call fails

  Scenario Outline: A bundle that cannot be used is refused without naming it
    Given the bundle setting <setting> points at <what>
    When a client is made with the environment of that setting
    Then making the client fails with a fixed answer
    And the answer does not contain the bundle's path

    Examples:
      | setting       | what                          |
      | SSL_CERT_FILE | a file that does not exist    |
      | SSL_CERT_FILE | a file with no certificate    |
      | SSL_CERT_DIR  | a folder with no certificate  |
      | SSL_CERT_DIR  | a folder that does not exist  |

  Scenario: HTTP_PROXY carries a plain request
    Given a local proxy
    When a client is made with the environment:
      | name       | value     |
      | HTTP_PROXY | {{proxy}} |
    And the client calls "http://updates.example.test/latest"
    Then the proxy was asked for "http://updates.example.test/latest"

  Scenario: HTTPS_PROXY carries a secure request through CONNECT
    Given a local proxy
    When a client is made with the environment:
      | name        | value     |
      | HTTPS_PROXY | {{proxy}} |
    And the client calls "https://vault.example.test/v1/sys/health"
    Then the proxy was asked to connect to "vault.example.test:443"

  Scenario Outline: NO_PROXY keeps a host off the proxy
    Given a local proxy
    When a client is made with the environment:
      | name        | value       |
      | HTTPS_PROXY | {{proxy}}   |
      | NO_PROXY    | <no_proxy>  |
    And the client calls "https://vault.example.test/"
    Then the proxy was not used

    Examples:
      | no_proxy           |
      | vault.example.test |
      | .example.test      |
      | *                  |
