#!/bin/bash
while read line; do
   aws s3 --recursive mv s3://<source-bucket>/SWVA/BHS/${line}/ s3://<source-bucket>/SWVA/BHS/${line}/Access/
done <dir.txt
