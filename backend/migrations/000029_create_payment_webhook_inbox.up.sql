-- Durable transport inbox for authenticated payment-provider webhook
-- deliveries. This table does not define financial idempotency or processing.
CREATE TABLE payment_webhook_inbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    provider TEXT NOT NULL,
    external_resource_id TEXT NOT NULL,
    notification_id TEXT,
    event_type TEXT,
    payload JSONB NOT NULL,
    payload_sha256 TEXT NOT NULL,
    signature_timestamp TIMESTAMPTZ,
    status TEXT NOT NULL DEFAULT 'received',
    attempts INTEGER NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    lease_token UUID,
    lease_expires_at TIMESTAMPTZ,
    last_error_code TEXT,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ,
    CONSTRAINT payment_webhook_inbox_id_provider_key UNIQUE (id, provider),
    CONSTRAINT payment_webhook_inbox_provider_check
        CHECK (length(btrim(provider)) BETWEEN 1 AND 80),
    CONSTRAINT payment_webhook_inbox_resource_check
        CHECK (length(btrim(external_resource_id)) BETWEEN 1 AND 255),
    CONSTRAINT payment_webhook_inbox_notification_check
        CHECK (notification_id IS NULL OR length(btrim(notification_id)) BETWEEN 1 AND 255),
    CONSTRAINT payment_webhook_inbox_event_type_check
        CHECK (event_type IS NULL OR length(btrim(event_type)) BETWEEN 1 AND 120),
    CONSTRAINT payment_webhook_inbox_payload_check
        CHECK (jsonb_typeof(payload) = 'object'),
    CONSTRAINT payment_webhook_inbox_payload_sha256_check
        CHECK (payload_sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT payment_webhook_inbox_status_check
        CHECK (status IN ('received', 'processing', 'retryable', 'processed', 'ignored', 'dead_letter')),
    CONSTRAINT payment_webhook_inbox_attempts_check CHECK (attempts >= 0),
    CONSTRAINT payment_webhook_inbox_lease_check CHECK (
        (status = 'processing' AND lease_token IS NOT NULL AND lease_expires_at IS NOT NULL) OR
        (status <> 'processing' AND lease_token IS NULL AND lease_expires_at IS NULL)
    ),
    CONSTRAINT payment_webhook_inbox_completion_check CHECK (
        (status IN ('processed', 'ignored', 'dead_letter')) = (completed_at IS NOT NULL)
    ),
    CONSTRAINT payment_webhook_inbox_error_code_check
        CHECK (last_error_code IS NULL OR last_error_code ~ '^[a-z0-9_:-]{1,100}$')
);

COMMENT ON TABLE payment_webhook_inbox IS
    'Durable webhook delivery envelope; transport identity is not financial idempotency.';
COMMENT ON COLUMN payment_webhook_inbox.external_resource_id IS
    'Provider resource identifier; application must authenticate its source before relying on it.';
COMMENT ON COLUMN payment_webhook_inbox.notification_id IS
    'Optional provider notification metadata; not trusted as a financial identity.';
COMMENT ON COLUMN payment_webhook_inbox.signature_timestamp IS
    'Provider signature timestamp, populated only after the application validates its format and signature.';
COMMENT ON COLUMN payment_webhook_inbox.last_error_code IS
    'Sanitized machine-readable error code only; do not store raw exception text or secrets.';

CREATE INDEX payment_webhook_inbox_claim_idx
    ON payment_webhook_inbox(available_at, received_at, id)
    WHERE status IN ('received', 'retryable');
CREATE INDEX payment_webhook_inbox_expired_lease_idx
    ON payment_webhook_inbox(lease_expires_at, received_at, id)
    WHERE status = 'processing';
CREATE INDEX payment_webhook_inbox_resource_idx
    ON payment_webhook_inbox(provider, external_resource_id, received_at DESC);

CREATE TABLE payment_webhook_replay_keys (
    provider TEXT NOT NULL,
    delivery_key_digest BYTEA NOT NULL,
    inbox_id UUID NOT NULL,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payment_webhook_replay_keys_pkey PRIMARY KEY (provider, delivery_key_digest),
    CONSTRAINT payment_webhook_replay_provider_check
        CHECK (length(btrim(provider)) BETWEEN 1 AND 80),
    CONSTRAINT payment_webhook_replay_digest_check
        CHECK (octet_length(delivery_key_digest) = 32),
    CONSTRAINT payment_webhook_replay_inbox_fk
        FOREIGN KEY (inbox_id, provider)
        REFERENCES payment_webhook_inbox(id, provider) ON DELETE RESTRICT
);

COMMENT ON TABLE payment_webhook_replay_keys IS
    'Temporary HTTP delivery replay identities stored only as SHA-256-sized digests; expiration policy is operationally pending.';
COMMENT ON COLUMN payment_webhook_replay_keys.delivery_key_digest IS
    'Digest of the authenticated delivery identity; never store raw signature material here.';
COMMENT ON COLUMN payment_webhook_replay_keys.expires_at IS
    'Optional expiry; NULL means no automatic expiry. No retention interval is assumed by this schema.';

CREATE INDEX payment_webhook_replay_expiry_idx
    ON payment_webhook_replay_keys(expires_at)
    WHERE expires_at IS NOT NULL;
