-- The merged PR a deploy shipped, apart from its ref, which for a release
-- is the deploy bot's comment rather than the PR. The deploys recorded so
-- far that came from a PR name it as their ref.
ALTER TABLE deploy ADD COLUMN pr TEXT NOT NULL DEFAULT '';

UPDATE deploy SET pr = ref WHERE ref LIKE 'https://github.com/%/pull/%';
