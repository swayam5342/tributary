-- +goose Up
-- Whether a nearly full account has files moved off it by itself. A user with no
-- routing row hasn't asked, so it's off.
ALTER TABLE upload_routing ADD COLUMN rebalance boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE upload_routing DROP COLUMN rebalance;
