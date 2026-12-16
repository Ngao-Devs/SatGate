# API Contract

## Canonical resources

The Go backend in `services/api` exposes the canonical API surface. The frontend in `apps/web/lib/api.ts` calls these paths directly:

| Resource | Path                           | Auth           | Notes                                                           |
| -------- | ------------------------------ | -------------- | --------------------------------------------------------------- |
| Forms    | `GET /api/forms`               | Bearer JWT     | Owner scoped                                                    |
| Form     | `GET /api/forms/:id`           | Bearer JWT     | 404 for other owners                                            |
| Forms    | `POST /api/forms`              | Bearer JWT     | `name`, `domain`, `amount_sats` (1–10000)                       |
| Form     | `PUT /api/forms/:id`           | Bearer JWT     | Owner scoped                                                    |
| Form     | `DELETE /api/forms/:id`        | Bearer JWT     | Cascades related records                                        |
| Messages | `GET /api/messages`            | Bearer JWT     | Paid messages for the authenticated owner                       |
| Invoice  | `POST /api/invoices`           | Public         | `form_id`, `sender_name`, `sender_email`, `body` (min 10 chars) |
| Invoice  | `GET /api/invoices/:id`        | Public         | `status`, `paid_at`; 404 when missing                           |
| Webhook  | `POST /api/webhooks/lightning` | HMAC signature | `X-SatGate-Signature`                                           |

## Terminology

**Form** and **message** are the canonical resource names. The older _site_ / _submission_ terminology is not used by the Go API or the frontend.

`POST /api/invoices` returns both `payment_request` and `payment_hash`. The frontend polls `GET /api/invoices/:payment_hash` and treats `status === "paid"` as settled. The Blink provider is configured with `BLINK_API_URL`, `BLINK_API_KEY` and `BLINK_WALLET_ID`; outside development all three must be set.

## Deferred surfaces

`POST /api/withdraw` is not implemented by the Go backend yet.
