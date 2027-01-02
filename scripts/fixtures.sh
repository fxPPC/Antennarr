#!/bin/sh
# Synthetic fixture generation is test preparation, not live transcoding.
set -eu
out=${1:-/opt/antennarr/fixtures}
mkdir -p "$out"
for size in 720 480; do
  case "$size" in 720) resolution=1280x720;; 480) resolution=854x480;; esac
  ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i "testsrc2=size=$resolution:rate=25" -f lavfi -i "sine=frequency=440:sample_rate=48000" -t 8 -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 25 -b:v 900k -c:a aac -b:a 96k -f mpegts "$out/$size.ts"
done
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=720x576:rate=25' -f lavfi -i 'sine=frequency=880:sample_rate=48000' -t 8 -c:v mpeg2video -g 12 -b:v 1500k -c:a mp2 -b:a 128k -f mpegts "$out/mpeg2.ts"
# A static commercial slate can have P-pictures shorter than the SPS/PPS.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'color=black:size=320x180:rate=25' -f lavfi -i 'sine=frequency=440:sample_rate=48000' -t 6 -c:v libx264 -preset veryfast -bf 0 -pix_fmt yuv420p -g 25 -b:v 200k -c:a aac -b:a 96k -f mpegts "$out/slate.ts"
# Remove one whole slice before muxing to exercise decoder concealment with intact TS counters.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=320x192:rate=25' -an -c:v libx264 -threads 1 -preset ultrafast -x264-params 'aud=1:slices=4:keyint=25' -frames:v 25 -f h264 "$out/slices.h264"
# Repeat one detailed source picture. Encoder rate control still makes
# many of its compressed pictures distinct and larger than a skipped frame.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=854x480:rate=25,trim=end_frame=1,loop=loop=-1:size=1:start=0,setpts=N/(25*TB)' -t 8 -c:v libx264 -threads 1 -preset ultrafast -pix_fmt yuv420p -g 25 -b:v 350k -an -f mpegts "$out/detailed-slate.ts"
# Reordered H.264 pictures can remain queued when a primary drops mid-GOP.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=320x180:rate=30000/1001' -f lavfi -i 'sine=frequency=660:sample_rate=48000' -t 5 -c:v libx264 -preset veryfast -g 30 -bf 3 -x264-params 'scenecut=0:b-adapt=0' -pix_fmt yuv420p -c:a aac -muxdelay 0 -f mpegts "$out/bframes.ts"
# High-frame-rate broadcasts can have valid B-picture reordering below 20 ms.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=320x180:rate=60000/1001' -f lavfi -i 'sine=frequency=440:sample_rate=48000' -t 5 -c:v libx264 -preset veryfast -pix_fmt yuv420p -g 30 -bf 1 -x264-params 'scenecut=0:b-adapt=0' -c:a aac -muxdelay 0 -f mpegts "$out/bframes-5994.ts"
# Open-GOP recovery pictures carry the same transport flag as a closed IDR.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=320x180:rate=25' -f lavfi -i 'sine=sample_rate=48000' -t 6 -c:v libx264 -preset veryfast -g 24 -bf 3 -x264-params 'open-gop=1:scenecut=0:b-adapt=0' -pix_fmt yuv420p -c:a aac -muxdelay 0 -f mpegts "$out/open-gop.ts"
# Decode an actual outgoing HEVC random-access picture for the dashboard.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=256x144:rate=25' -t 0.3 -c:v libx265 -x265-params 'pools=none:frame-threads=1:log-level=error' -threads 1 -f mpegts "$out/hevc.ts"
# A full spare with audio, distinct from the short thumbnail-only picture above.
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi -i 'testsrc2=size=720x576:rate=25' -f lavfi -i 'sine=frequency=440:sample_rate=48000' -t 8 -c:v libx265 -preset ultrafast -x265-params 'pools=none:frame-threads=1:log-level=error:keyint=25:min-keyint=25:open-gop=0' -pix_fmt yuv420p -threads 1 -g 25 -b:v 900k -c:a aac -b:a 96k -f mpegts "$out/hevc576.ts"
