-- Drop the helper tables this migration created. Their sequences go with them (OWNED BY)
-- and so do the foreign keys from reactions/notifications to notes.
DROP TABLE IF EXISTS public.trees;
DROP TABLE IF EXISTS public.seens;
DROP TABLE IF EXISTS public.relays;
DROP TABLE IF EXISTS public.reactions;
DROP TABLE IF EXISTS public.notifications;
DROP TABLE IF EXISTS public.follows;
DROP TABLE IF EXISTS public.bookmarks;
DROP TABLE IF EXISTS public.blocks;

-- Undo what this migration added to notes and profiles (those tables belong to 000001/000002).
-- fk_profiles_notes goes first, because it depends on profiles_pkey1.
DROP TRIGGER IF EXISTS delete_trigger ON public.notes;
ALTER TABLE public.notes DROP CONSTRAINT IF EXISTS fk_profiles_notes;
ALTER TABLE public.notes DROP CONSTRAINT IF EXISTS notes_event_id_key;
ALTER TABLE public.notes DROP CONSTRAINT IF EXISTS notes_pkey;
ALTER TABLE public.profiles DROP CONSTRAINT IF EXISTS profiles_pubkey_key;
ALTER TABLE public.profiles DROP CONSTRAINT IF EXISTS profiles_pkey1;
ALTER TABLE public.notes ALTER COLUMN id DROP DEFAULT;
ALTER TABLE public.profiles ALTER COLUMN id DROP DEFAULT;

DROP INDEX IF EXISTS public.idx_notes_etags;
DROP INDEX IF EXISTS public.idx_notes_event_id;
DROP INDEX IF EXISTS public.idx_notes_kind;
DROP INDEX IF EXISTS public.idx_notes_ptags;
DROP INDEX IF EXISTS public.idx_notes_pubkey;
DROP INDEX IF EXISTS public.idx_notes_root;
DROP INDEX IF EXISTS public.idx_notes_urls;
DROP INDEX IF EXISTS public.idx_profile_pubkey;
DROP INDEX IF EXISTS public.idx_profile_urls;
DROP INDEX IF EXISTS public.idx_profiles_pubkey;

DROP FUNCTION IF EXISTS public.delete_submission();
DROP TYPE IF EXISTS public.vote;
