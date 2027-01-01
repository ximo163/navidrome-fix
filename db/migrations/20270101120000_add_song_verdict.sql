-- +goose Up
-- +goose StatementBegin
CREATE TABLE song_verdict (
	user_id VARCHAR(255) NOT NULL REFERENCES user(id) ON DELETE CASCADE ON UPDATE CASCADE,
	media_file_id VARCHAR(255) NOT NULL REFERENCES media_file(id) ON DELETE CASCADE ON UPDATE CASCADE,
	-- 'disliked', 'tired' or 'kept'
	verdict VARCHAR(16) NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (user_id, media_file_id)
);
CREATE INDEX song_verdict_media_file_id ON song_verdict(media_file_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE song_verdict;
-- +goose StatementEnd
