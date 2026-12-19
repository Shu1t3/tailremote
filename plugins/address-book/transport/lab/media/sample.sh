#!/bin/sh
set -eu
# Each access unit starts with an AUD, then inline SPS/PPS and an IDR.
exec ffmpeg -nostdin -loglevel error -f lavfi -i testsrc2=size=320x180:rate=10 \
    -t 2 -an -pix_fmt yuv420p -c:v libx264 -preset veryfast -profile:v baseline \
    -crf 30 -g 1 -x264-params aud=1:repeat-headers=1 -f h264 "${1:?output .h264}"
