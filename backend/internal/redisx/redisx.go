package redisx

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	StreamDownloads = "iavi:playme:stream:downloads"
	StreamHistory   = "iavi:playme:stream:history"
	ChannelEvents   = "iavi:playme:channel:events"
	ChannelPlayer   = "iavi:playme:channel:player"
	ConsumerGroup   = "playme-workers"

	KeyQueue     = "iavi:playme:queue"
	KeyShuffle   = "iavi:playme:shuffle"
	KeySettings  = "iavi:playme:settings"
	KeyCatalog   = "iavi:playme:catalog"
	KeyDownloads = "iavi:playme:downloads"
	KeyFavorites = "iavi:playme:favorites"
	KeyHistory   = "iavi:playme:history"
	KeyPlaylists = "iavi:playme:playlists"
)

func New(ctx context.Context, addr string) (*redis.Client, error) {
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rdb.Ping(cctx).Err(); err != nil {
		return nil, err
	}
	return rdb, nil
}
