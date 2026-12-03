---
type: added
---
An S3 bucket for replays and source maps in `Admin > Storage`

- Owlee tests the bucket before it saves it, then moves the stored replays and source maps from the database to the bucket in the background. Turning `Store in the bucket` off moves them back
