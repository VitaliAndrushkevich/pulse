-- Add the read_write role (view and edit monitors, no administrative access).
-- Existing rows keep their current role.
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users
    ADD CONSTRAINT users_role_check CHECK (role IN ('admin', 'read_write', 'read_only'));
