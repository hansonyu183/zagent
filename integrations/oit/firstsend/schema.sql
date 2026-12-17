CREATE SCHEMA oit_channel;
CREATE TABLE oit_channel.first_send (
    ledger text NOT NULL,
    operator_id text NOT NULL,
    client_request_id text NOT NULL,
    message_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    conversation_id text NOT NULL,
    entry text NOT NULL,
    ab_number text,
    ab_selection jsonb,
    payable_filters boolean NOT NULL DEFAULT false,
    fingerprint bytea NOT NULL,
    attempted boolean NOT NULL DEFAULT false,
    PRIMARY KEY (ledger, operator_id, client_request_id)
);
CREATE INDEX ON oit_channel.first_send (ledger, operator_id, conversation_id);
