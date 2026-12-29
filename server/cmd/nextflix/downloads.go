package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"nextflix/internal/modules/downloads"
	"nextflix/internal/modules/streaming"
	"nextflix/internal/modules/subtitles"
)

// The rest of the progress is timing the subtitles and adding them
const downloadWriteShare = 0.95

// downloadMedia lets the downloads module find sources and subtitles and write files.
type downloadMedia struct {
	streaming *streaming.Service
	subtitles *subtitles.Service
}

func downloadQuery(d downloads.Download) streaming.DownloadQuery {
	return streaming.DownloadQuery{MediaType: d.MediaType, Title: d.Title, Year: d.Year, Season: d.Season, Episode: d.Episode,
		TmdbID: d.TmdbID, Runtime: d.Runtime, MaxQuality: d.MaxQuality, HEVC: d.HEVC, HDR: d.HDR, Lang: d.Lang}
}

func (m downloadMedia) Find(ctx context.Context, d downloads.Download, avoid []string) (downloads.Source, error) {
	q := downloadQuery(d)
	q.Avoid = avoid
	src, err := m.streaming.FindDownload(ctx, q)
	return downloads.Source(src), err
}

func (m downloadMedia) Write(ctx context.Context, d downloads.Download, src downloads.Source, langs []string,
	dir, out string, progress func(float64)) (audio, subs []string, err error) {
	found := m.subtitles.ForDownload(ctx, subtitles.Query{TmdbID: d.TmdbID, MediaType: d.MediaType, Season: d.Season,
		Episode: d.Episode, Hash: src.Hash, Index: src.Index, Langs: langs, Title: src.Release, Year: d.Year, UILang: d.Lang})
	raw := filepath.Join(dir, "raw.mp4")
	w := streaming.DownloadWrite{Hash: src.Hash, Index: src.Index, Title: d.Title, HEVC: d.HEVC, OwnSubs: found.Own(), Out: raw,
		OrigLang: m.streaming.DownloadOrigLang(downloadQuery(d)),
		Progress: func(p float64) { progress(p * downloadWriteShare) }}
	if d.MediaType == "tv" {
		w.Title = fmt.Sprintf("%s S%02dE%02d", d.Title, d.Season, d.Episode)
	}
	// The player's order: the viewer's pick, a Turkish profile's dub, the original
	if d.AudioLang != "original" {
		w.AudioLangs = append(w.AudioLangs, d.AudioLang)
		if d.Lang == "tr" {
			w.AudioLangs = append(w.AudioLangs, "tr")
		}
	}
	w.AudioLangs = append(w.AudioLangs, "original")
	if audio, err = m.streaming.WriteDownload(ctx, w); err != nil {
		return nil, nil, err
	}
	var tracks []streaming.DownloadSub
	for i, s := range found.Timed(ctx) {
		sub := streaming.DownloadSub{Lang: s.Lang}
		if len(s.VTT) > 0 {
			sub.Path = filepath.Join(dir, strconv.Itoa(i)+".vtt")
			if err := os.WriteFile(sub.Path, s.VTT, 0o600); err != nil {
				return nil, nil, err
			}
		} else if sub.Own = slices.Index(w.OwnSubs, s.Stream); sub.Own < 0 {
			continue
		}
		tracks = append(tracks, sub)
		subs = append(subs, s.Lang)
	}
	return audio, subs, m.streaming.FinishDownload(ctx, raw, out, tracks, subtitleShown(d, audio, subs))
}

// subtitleShown is the players' rule for starting with a subtitle (web pickSubtitle), for the first track.
func subtitleShown(d downloads.Download, audio, subs []string) bool {
	if len(subs) == 0 || d.SubLang == "off" {
		return false
	}
	if d.SubLang != "" {
		return subs[0] == d.SubLang
	}
	return d.Lang == "tr" && subs[0] == "tr" && (len(audio) == 0 || audio[0] != "tr")
}

func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		log.Printf("%s=%q is not a positive number, using %d", key, v, def)
		return def
	}
	return n
}
