CREATE TABLE IF NOT EXISTS nexuspay_operational_state (
    kind TEXT NOT NULL,
    state_key TEXT NOT NULL,
    demo BOOLEAN NOT NULL DEFAULT FALSE,
    payload BYTEA NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, state_key, demo)
);
