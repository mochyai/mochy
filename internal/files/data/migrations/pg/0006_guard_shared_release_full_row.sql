-- Preserve the entire OLD row (not only state and version) when guarding a
-- shared or referenced object against release, while still reporting 1 affected
-- row to callers (RETURN OLD, not RETURN NULL).
CREATE OR REPLACE FUNCTION files_objects_guard_shared_release() RETURNS trigger AS $$
BEGIN
    IF NEW.state = 'released' AND OLD.state IN ('committed', 'bound') AND (
        EXISTS (SELECT 1 FROM files_references WHERE owner = OLD.owner AND object_id = OLD.id AND revoked_at IS NULL)
        OR (SELECT COUNT(*) FROM files_entries WHERE owner = OLD.owner AND object_id = OLD.id) > 1
    ) THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
