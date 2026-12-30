-- +goose Up
-- +goose StatementBegin

-- Empty for a shared library. Not a foreign key: when the user is deleted the library must stay private, not become shared.
ALTER TABLE library ADD COLUMN owner_id VARCHAR(255) NOT NULL DEFAULT '';

CREATE TABLE song_upload (
	id VARCHAR(255) NOT NULL PRIMARY KEY,
	-- NULL until a scan imports the file
	media_file_id VARCHAR(255) REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	user_id VARCHAR(255) NOT NULL REFERENCES user(id) ON DELETE CASCADE ON UPDATE CASCADE,
	library_id INTEGER NOT NULL REFERENCES library(id) ON DELETE CASCADE,
	path VARCHAR NOT NULL,
	sha256 VARCHAR(64) NOT NULL,
	size INTEGER NOT NULL,
	error VARCHAR NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX song_upload_media_file_id ON song_upload(media_file_id);
CREATE INDEX song_upload_user_id ON song_upload(user_id, created_at);
CREATE INDEX song_upload_library_id ON song_upload(library_id);

CREATE TABLE trash_item (
	id VARCHAR(255) NOT NULL PRIMARY KEY,
	media_file_id VARCHAR(255) NOT NULL REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	library_id INTEGER NOT NULL REFERENCES library(id) ON DELETE CASCADE,
	-- Relative to the trash folder
	path VARCHAR NOT NULL,
	-- Relative to the library. The media_file row gets another path, so a new file can take this one
	original_path VARCHAR NOT NULL,
	deleted_by VARCHAR(255) NOT NULL DEFAULT '',
	deleted_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX trash_item_media_file_id ON trash_item(media_file_id);
CREATE INDEX trash_item_library_id ON trash_item(library_id);

CREATE TABLE song_label (
	user_id VARCHAR(255) NOT NULL REFERENCES user(id) ON DELETE CASCADE ON UPDATE CASCADE,
	name VARCHAR(255) NOT NULL COLLATE NOCASE,
	media_file_id VARCHAR(255) NOT NULL REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (user_id, name, media_file_id)
);
CREATE INDEX song_label_media_file_id ON song_label(media_file_id);

CREATE TABLE play_event (
	user_id VARCHAR(255) NOT NULL REFERENCES user(id) ON DELETE CASCADE ON UPDATE CASCADE,
	-- Chosen by the client, so sending an event twice records it once
	id VARCHAR(255) NOT NULL,
	media_file_id VARCHAR(255) NOT NULL REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	started_at INTEGER NOT NULL,
	played_ms INTEGER NOT NULL,
	completed BOOLEAN NOT NULL DEFAULT FALSE,
	skipped BOOLEAN NOT NULL DEFAULT FALSE,
	client VARCHAR(255) NOT NULL DEFAULT '',
	PRIMARY KEY (user_id, id)
);
CREATE INDEX play_event_user_time ON play_event(user_id, started_at);
CREATE INDEX play_event_media_file_id ON play_event(media_file_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE play_event;
DROP TABLE song_label;
DROP TABLE trash_item;
DROP TABLE song_upload;
ALTER TABLE library DROP COLUMN owner_id;
-- +goose StatementEnd
