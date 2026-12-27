-- Nullable generation stamp binding pending/staged entry objects to the
-- namespace epoch active when their upload or write began. NULL means unstamped
-- pre-upgrade row (fail-closed only when overlapping a gated namespace prefix).
ALTER TABLE files_objects ADD COLUMN bound_epoch INTEGER;

-- Recreate the shared-release full-row guard trigger so bound_epoch is also
-- restored whenever a shared or referenced object rejects transition to released.
DROP TRIGGER IF EXISTS files_objects_guard_shared_release;

CREATE TRIGGER files_objects_guard_shared_release
    AFTER UPDATE OF state ON files_objects
    FOR EACH ROW
    WHEN NEW.state = 'released' AND OLD.state IN ('committed', 'bound') AND (
        EXISTS (SELECT 1 FROM files_references WHERE owner = OLD.owner AND object_id = OLD.id AND revoked_at IS NULL)
        OR (SELECT COUNT(*) FROM files_entries WHERE owner = OLD.owner AND object_id = OLD.id) > 1
    )
BEGIN
    UPDATE files_objects
       SET owner       = OLD.owner,
           id          = OLD.id,
           use         = OLD.use,
           size        = OLD.size,
           hash        = OLD.hash,
           md5         = OLD.md5,
           media_type  = OLD.media_type,
           name        = OLD.name,
           target      = OLD.target,
           state       = OLD.state,
           expires_at  = OLD.expires_at,
           idem_key    = OLD.idem_key,
           blob_key    = OLD.blob_key,
           version     = OLD.version,
           bound_epoch = OLD.bound_epoch
     WHERE rowid = NEW.rowid;
END;
