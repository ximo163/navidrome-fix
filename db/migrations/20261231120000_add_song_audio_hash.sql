-- +goose Up
-- +goose StatementBegin
CREATE TABLE song_audio_hash (
	media_file_id VARCHAR(255) NOT NULL PRIMARY KEY REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	-- 'audio' for the audio without tags, 'file' for the whole file
	kind VARCHAR(16) NOT NULL,
	md5 VARCHAR(32) NOT NULL,
	-- Size and time of the file that was read, to tell when it changed
	size INTEGER NOT NULL,
	file_time INTEGER NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE song_audio_hash;
-- +goose StatementEnd
