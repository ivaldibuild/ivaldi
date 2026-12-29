# Notifications

Ivaldi tells people about work that waits for them. Approval requests are one: when a Deployment waits for a human, the people who could approve it are told, and when it is decided, the person who asked hears the outcome. Agent Sessions are the other: the person who started one is told when it waits for them when it fails, and when its pull request is merged or closed ([design](../design/notifications.md)).

Every notification appears in the web app's inbox. Email is optional and off until you configure an SMTP server or Resend.

## Who is told

- A waiting approval request goes to the owning Team's members who could decide it. If none of them could, it goes to the Organization's owners and admins who could. Nobody is told about a request they cannot decide, and the person who asked is never asked to approve it.
- An approval or a rejection goes to the person who asked, or the person whose agent Session asked.
- A Session whose Agent [asked a question](workers.md#ivaldis-tools) or [has a plan to approve](workers.md#approving-a-plan-first), or that failed, goes to the person who started it. A failure says why. Stopping a Session tells no one, and neither does one that a service account started.
- A Session's pull request that was merged, or closed without being merged, goes to the same person, and says what that did to the Work Item.

Notifications run in `serve`, which reads the outbox stream with its own consumer group:

```yaml
notifications:
  consumer_group: notifications   # default
  concurrency: 10                 # default
  dead_letter_stream: ivaldi:control-plane:events:notifications:dead
```

## Email

Emails go through your SMTP server, or through [Resend's API](#resend) where SMTP is blocked, as it is on some hosting plans.

### SMTP

```yaml
external_url: https://ivaldi.example.com
notifications:
  email:
    smtp_address: smtp.example.com:587
    username: ivaldi
    password_file: /etc/ivaldi/smtp-password
    from: Ivaldi <ivaldi@example.com>
    tls: starttls
```

| Key | Environment variable | Meaning |
|---|---|---|
| `smtp_address` | `IVALDI_NOTIFICATIONS_EMAIL_SMTP_ADDRESS` | `host:port` of the SMTP server. Email is off while it is empty. |
| `username` | `IVALDI_NOTIFICATIONS_EMAIL_USERNAME` | Account to authenticate as, if the server needs one. |
| `password_file` | `IVALDI_NOTIFICATIONS_EMAIL_PASSWORD_FILE` | File holding the account's password. Mount it from a Kubernetes Secret. `IVALDI_NOTIFICATIONS_EMAIL_PASSWORD` sets it directly instead. |
| `from` | `IVALDI_NOTIFICATIONS_EMAIL_FROM` | The sender, such as `Ivaldi <ivaldi@example.com>`. Your server must be allowed to send as it. |
| `provider` | `IVALDI_NOTIFICATIONS_EMAIL_PROVIDER` | `smtp` (the default) or [`resend`](#resend). |
| `tls` | `IVALDI_NOTIFICATIONS_EMAIL_TLS` | `starttls` (the default, usually port 587), `tls` (implicit TLS, usually port 465), or `none`. |

- With `starttls`, Ivaldi refuses to send if the server does not offer STARTTLS, so the password never travels in plain text.
- `none` is only allowed when the server is on the same host (`localhost` or a loopback address), such as a local relay or a mail catcher like Mailpit during development.

### Resend

[Resend](https://resend.com) takes emails over HTTPS, so it works where outgoing SMTP does not.

```yaml
external_url: https://ivaldi.example.com
notifications:
  email:
    provider: resend
    api_key_file: /etc/ivaldi/resend-api-key
    from: Ivaldi <ivaldi@example.com>
```

| Key | Environment variable | Meaning |
|---|---|---|
| `provider` | `IVALDI_NOTIFICATIONS_EMAIL_PROVIDER` | `resend`. Email is then on, and the SMTP keys are ignored. |
| `api_key_file` | `IVALDI_NOTIFICATIONS_EMAIL_API_KEY_FILE` | File holding a Resend API key. One with only sending access is enough. `IVALDI_NOTIFICATIONS_EMAIL_API_KEY` sets it directly instead. |
| `from` | `IVALDI_NOTIFICATIONS_EMAIL_FROM` | The sender. Its domain must be verified in Resend. |

If you used Resend over SMTP before, the SMTP password is an API key, so you can use the same value.

### What an email carries

Links in emails are made from `external_url`, where the control plane serves the web app, so set it to the address people use.

An email carries the notification's title and text and a link to the request. It never carries the request's details or any secret.

### Delivery

- Each person gets an email only if their account has an email address. One without is skipped and still sees the notification in the inbox.
- If the server refuses or cannot be reached, sending stops; the event is handled again later and only the emails not yet sent are retried.
- One event's emails get half of `events.claim_idle_timeout` (default 5 minutes, so 2.5 minutes). Emails left when that runs out wait for the event's next delivery, so a slow server never keeps an event long enough for another consumer to take it over and send the same emails at once. After the consumer's last attempt the event moves to the dead-letter stream and those emails are not sent; the notifications stay in the inbox.
- Resend limits requests per second. Ivaldi waits and tries again, up to three times, before leaving an email for the event's next delivery.
- Rarely, an email sent over SMTP can arrive twice: if `serve` stops after the server accepted a message but before Ivaldi recorded it. SMTP has no way to send a message idempotently, so a duplicate is preferred to a missed email. Resend is given the notification's ID, and sends one email for it within 24 hours.
- Every send failure is logged with the notification's ID.
