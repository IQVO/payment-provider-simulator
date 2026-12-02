Feature: Delegated test tokens with limits
  A token minted with limits (currency, maximum amount, expiry) carries them
  with it: authorize, reauthorize and capture refuse what breaks them with the
  final 402 payment-declined, code TOKEN_LIMIT_EXCEEDED, naming the limit.
  A token without limits behaves exactly as before.

  Scenario: A token limited to 5000 minor units refuses a capture of 5001
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    And a hold of 5000 EUR with that token
    When I capture 5001
    Then the response status is 402
    And the problem type is "payment-declined"
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "maxAmountMinor"
    When I capture 5000
    Then the response status is 201

  Scenario: An authorization above the maximum amount is refused and places no hold
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    When I authorize 5001 in EUR with that token
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "maxAmountMinor"

  Scenario: An authorization at the maximum amount is accepted
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    When I authorize 5000 in EUR with that token
    Then the response status is 201

  Scenario: An authorization in another currency is refused
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    When I authorize 100 in BRL with that token
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "currency"

  Scenario: An authorization after the token expired is refused
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    When 61 seconds pass
    And I authorize 100 in EUR with that token
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "expiresAt"

  Scenario: A capture after the token expired is refused although the hold is still open
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    And a hold of 1000 EUR with that token
    When 61 seconds pass
    And I capture 100
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "expiresAt"

  Scenario: A reauthorization above the maximum amount is refused and the old hold stays
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    And a hold of 1000 EUR with that token
    When I reauthorize the hold for 5001
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the hold shows remaining 1000
    When I reauthorize the hold for 5000
    Then the response status is 201

  Scenario: The reauthorized hold keeps the limits of its token
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    And a hold of 1000 EUR with that token
    And I reauthorize the hold for 2000
    When 61 seconds pass
    And I capture 100 on the new hold
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"
    And the problem detail names the limit "expiresAt"

  Scenario: Releasing money is never limited
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    And a hold of 1000 EUR with that token
    And I capture 400
    When 61 seconds pass
    And I refund 400
    Then the response status is 201

  Scenario: A refused capture replays byte for byte under the same Idempotency-Key
    Given a token for scenario "approve" limited to 5000 minor units of EUR
    And a hold of 5000 EUR with that token
    When I capture 5001 under key "cap-1"
    And I capture 5001 under key "cap-1"
    Then the answer is a replay
    And the last two answers are byte for byte the same

  Scenario: A replayed success is not re-checked against the expiry
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    When I authorize 100 in EUR with that token under key "auth-1"
    And 120 seconds pass
    And I authorize 100 in EUR with that token under key "auth-1"
    Then the response status is 201
    And the answer is a replay

  Scenario: A new key after the expiry gets the refusal
    Given a token for scenario "approve" limited to 5000 minor units of EUR for 60 seconds
    When I authorize 100 in EUR with that token under key "auth-1"
    And 120 seconds pass
    And I authorize 100 in EUR with that token under key "auth-2"
    Then the response status is 402
    And the decline code is "TOKEN_LIMIT_EXCEEDED"

  Scenario: A token without limits is not limited
    Given a token for scenario "approve"
    When I authorize 99999999 in BRL with that token
    Then the response status is 201

  Scenario: The token answer echoes the limits
    When I mint a token for scenario "approve" with limits {"currency":"EUR","maxAmountMinor":5000,"expiresInSeconds":300}
    Then the response status is 201
    And the token answer echoes the limit "maxAmountMinor" as 5000
    And the token answer echoes the limit "expiresInSeconds" as 300

  Scenario Outline: Limits that make no sense are refused
    When I mint a token for scenario "<scenario>" with limits <limits>
    Then the response status is 422
    And the problem type is "validation-failed"

    Examples:
      | scenario           | limits                                      |
      | approve            | {}                                          |
      | approve            | {"maxAmountMinor":5000}                     |
      | approve            | {"currency":"eur"}                          |
      | approve            | {"currency":"EUR","maxAmountMinor":-1}      |
      | approve            | {"currency":"EUR","expiresInSeconds":-1}    |
      | decline            | {"currency":"EUR"}                          |
      | timeout            | {"currency":"EUR"}                          |
      | insufficient-funds | {"currency":"EUR"}                          |
