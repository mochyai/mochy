-- Nullable generation stamp binding pending/staged entry objects to the
-- namespace epoch active when their upload or write began. NULL means unstamped
-- pre-upgrade row (fail-closed only when overlapping a gated namespace prefix).
ALTER TABLE files_objects ADD COLUMN bound_epoch bigint;
