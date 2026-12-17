#!/usr/bin/env bash
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)/media"

mkdir -p "$DIR/hls"

ffmpeg -hide_banner -loglevel error -y \
    -f lavfi -i "testsrc2=size=320x180:rate=24" \
    -f lavfi -i "sine=frequency=440:sample_rate=48000" \
    -t 12 \
    -c:v libx264 \
    -preset fast \
    -crf 28 \
    -pix_fmt yuv420p \
    -g 48 \
    -sc_threshold 0 \
    -c:a aac \
    -b:a 48k \
    -movflags +faststart \
    "$DIR/sample.mp4"

ffmpeg -hide_banner -loglevel error -y \
    -i "$DIR/sample.mp4" \
    -c:v libvpx \
    -crf 32 \
    -b:v 200k \
    -c:a libopus \
    -b:a 32k \
    "$DIR/sample.webm"

ffmpeg -hide_banner -loglevel error -y \
    -i "$DIR/sample.mp4" \
    -c copy \
    -hls_time 2 \
    -hls_list_size 0 \
    -hls_playlist_type vod \
    -hls_segment_filename "$DIR/hls/segment_%03d.ts" \
    -f hls \
    "$DIR/hls/index.m3u8"

du -ah "$DIR"
