-- read_write distinction is lost on rollback: those users become read_only.
UPDATE users SET role = 'read_only' WHERE role = 'read_write';
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users
    ADD CONSTRAINT users_role_check CHECK (role IN ('admin', 'read_only'));
