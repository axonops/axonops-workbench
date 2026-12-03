# TLS files reach the cluster as PEM text, either given in the request or
# redeemed from a single-use grant of an open-file dialog. A path is never
# accepted, so the web view cannot make Go read a file it names.
#
# Isolation: grants are an in-memory stand-in for the files service.
Feature: TLS settings of a Cassandra connection
  As a workbench user
  I want my CA and client certificates to be used for the connection
  So that traffic to the cluster is encrypted and verified

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"

  Scenario: Without TLS the cluster is reached in clear
    When I connect
    Then the operation succeeds
    And the cluster was not asked to use TLS

  Scenario: TLS files are ignored when TLS is not enabled
    Given the request holds TLS files but TLS is not enabled
    When I connect
    Then the operation succeeds
    And the cluster was not asked to use TLS

  Scenario: TLS with host verification is passed to the cluster
    Given the request enables TLS with host verification
    When I connect
    Then the operation succeeds
    And the cluster was asked to use TLS with host verification

  Scenario: Certificates given as PEM text are passed to the cluster
    Given the request gives the CA certificate as the certificate "ca-one"
    And the request gives the client certificate as the certificate "cert-one"
    And the request gives the client key as the certificate "key-one"
    When I connect
    Then the operation succeeds
    And the cluster was asked to use TLS
    And the cluster was given the CA certificate "ca-one"
    And the cluster was given the client certificate "cert-one"
    And the cluster was given the client key "key-one"

  Scenario: Certificates given as grants are redeemed and passed to the cluster
    Given the grant "grant-ca" holds the certificate "ca-two"
    And the grant "grant-cert" holds the certificate "cert-two"
    And the grant "grant-key" holds the certificate "key-two"
    And the request gives the CA certificate as the grant "grant-ca"
    And the request gives the client certificate as the grant "grant-cert"
    And the request gives the client key as the grant "grant-key"
    When I connect
    Then the operation succeeds
    And the cluster was given the CA certificate "ca-two"
    And the cluster was given the client certificate "cert-two"
    And the cluster was given the client key "key-two"

  Scenario: PEM text and grants can be mixed across files
    Given the grant "grant-ca" holds the certificate "ca-two"
    And the request gives the CA certificate as the grant "grant-ca"
    And the request gives the client certificate as the certificate "cert-one"
    And the request gives the client key as the certificate "key-one"
    When I connect
    Then the operation succeeds
    And the cluster was given the CA certificate "ca-two"
    And the cluster was given the client certificate "cert-one"

  Scenario: A CA certificate alone is enough
    Given the request gives the CA certificate as the certificate "ca-one"
    When I connect
    Then the operation succeeds

  Scenario: A file given both as text and as a grant is rejected
    Given the grant "grant-ca" holds the certificate "ca-two"
    And the request gives the CA certificate as the certificate "ca-one"
    And the request gives the CA certificate as the grant "grant-ca"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

  Scenario Outline: Text that is not a certificate is rejected
    Given the request gives the <file> as text that is not a certificate
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | file               |
      | CA certificate     |
      | client certificate |
      | client key         |

  Scenario: A certificate over the size limit is rejected
    Given the request gives the CA certificate as a certificate larger than the size limit
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

  Scenario: A client certificate without its key is rejected
    Given the request gives the client certificate as the certificate "cert-one"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

  Scenario: A client key without its certificate is rejected
    Given the request gives the client key as the certificate "key-one"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

  Scenario: A grant that was never issued is refused
    Given the application can redeem certificate grants
    And the request gives the CA certificate as the grant "unknown"
    When I connect
    Then the operation fails with a cql grant error
    And the cluster was not contacted

  Scenario: A grant whose file is not a certificate is refused
    Given the grant "grant-text" holds text that is not a certificate
    And the request gives the CA certificate as the grant "grant-text"
    When I connect
    Then the operation fails with a cql grant error
    And the cluster was not contacted

  Scenario: Grants cannot be used when the application cannot redeem them
    Given the request gives the CA certificate as the grant "grant-ca"
    When I connect
    Then the operation fails with a cql grant error
    And the cluster was not contacted

  Scenario: A certificate the cluster cannot verify is reported as a TLS failure
    Given the request gives the CA certificate as the certificate "ca-one"
    And the cluster fails to open sessions with a cql tls error mentioning the host and the password
    When I connect
    Then the operation fails with a cql tls error
    And the error text does not mention "db.example.com"
