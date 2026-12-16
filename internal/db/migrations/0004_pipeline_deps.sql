-- Per-pipeline build dependency installation and network policy.
--
-- network: allow the build container to reach the network. Off by default.
-- deps_install: none | auto | command.
--   auto    -> the runner installs [depends].build with the image's package
--              manager before the first build stage.
--   command -> the runner runs deps_command verbatim before the first stage.
-- deps_command is only used with deps_install = 'command'.
ALTER TABLE pipelines ADD COLUMN network INTEGER NOT NULL DEFAULT 0;
ALTER TABLE pipelines ADD COLUMN deps_install TEXT NOT NULL DEFAULT 'none';
ALTER TABLE pipelines ADD COLUMN deps_command TEXT NOT NULL DEFAULT '';
