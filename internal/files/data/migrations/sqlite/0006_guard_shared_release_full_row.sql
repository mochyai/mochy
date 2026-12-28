-- Preserve every column of files_objects (not only state and version) when
-- guarding a shared or referenced object against release, while keeping
-- RowsAffected() == 1 (SQLite BEFORE UPDATE + RAISE(IGNORE) yields 0 rows
-- affected, which breaks rolled-back callers' ExpectOne CAS checks).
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
       SET owner      = OLD.owner,
           id         = OLD.id,
           use        = OLD.use,
           size       = OLD.size,
           hash       = OLD.hash,
           md5        = OLD.md5,
           media_type = OLD.media_type,
           name       = OLD.name,
           target     = OLD.target,
           state      = OLD.state,
           expires_at = OLD.expires_at,
           idem_key   = OLD.idem_key,
           blob_key   = OLD.blob_key,
           version    = OLD.version
     WHERE rowid = NEW.rowid;
END;
