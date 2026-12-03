Feature: Insufficient funds and authentication denied
  Two more deterministic declines next to decline: the token names the
  outcome, the decline is final, and no hold is placed.

  Scenario Outline: A declining token is a final 402 with its own code
    Given a token for scenario "<scenario>"
    When I authorize 1000 EUR with that token
    Then the response status is 402
    And the problem type is "payment-declined"
    And the decline code is "<code>"

    Examples:
      | scenario              | code                  |
      | decline               | CARD_DECLINED         |
      | insufficient-funds    | INSUFFICIENT_FUNDS    |
      | authentication-denied | AUTHENTICATION_DENIED |

  Scenario: The bare literal tokens work without minting
    When I authorize 1000 EUR with the token "tok_insufficient-funds"
    Then the response status is 402
    And the decline code is "INSUFFICIENT_FUNDS"
    When I authorize 1000 EUR with the token "tok_authentication-denied_run-1"
    Then the response status is 402
    And the decline code is "AUTHENTICATION_DENIED"

  Scenario: A decline replays under the same Idempotency-Key
    Given a token for scenario "insufficient-funds"
    When I authorize 1000 EUR with that token under key "k-1"
    And I authorize 1000 EUR with that token under key "k-1"
    Then the answer is a replay
    And the last two answers are byte for byte the same

  Scenario: A declining token still checks the amount
    Given a token for scenario "authentication-denied"
    When I authorize 0 EUR with that token
    Then the response status is 422
    And the problem type is "validation-failed"
