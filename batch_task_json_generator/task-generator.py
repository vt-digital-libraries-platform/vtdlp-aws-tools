#!/usr/bin/python3
import json, boto3, os, sys, shutil, re
from datetime import datetime, timezone
from random import randrange

def get_matching_s3_keys(bucket, prefix="", suffix=""):
    """
    Generate objects in an S3 bucket.
    :param bucket: Name of the S3 bucket.
    :param prefix: Only fetch objects whose key starts with
        this prefix (optional).
    :param suffix: Only fetch objects whose keys end with
        this suffix (optional).
    """
    s3 = boto3.client("s3")
    kwargs = {"Bucket": bucket}

    if isinstance(prefix, str):
        kwargs["Prefix"] = prefix

    while True:
        resp = s3.list_objects_v2(**kwargs)
        try:
            contents = resp["Contents"]
        except KeyError:
            return
        for obj in contents:
            key = obj["Key"]
            if key.startswith(prefix) and key.endswith(suffix):
                yield key

        try:
            kwargs["ContinuationToken"] = resp["NextContinuationToken"]
        except KeyError:
            break



def generate_json(
    runId,
    jobName,
    jobQueue,
    jobDefinition,
    awsRegion,
    collectionIdentifier,
    accessDir,
    awsSrcBucket,
    awsDestBucket,
    destPrefix,
    destUrl,
    csvPath,
    csvName,
):
    return {
        "runId": runId,
        "jobName": jobName,
        "jobQueue": jobQueue,
        "jobDefinition": jobDefinition,
        "command": "./createiiif.sh",
        "environment": [
            {"name": "AWS_REGION", "value": awsRegion},
            {"name": "COLLECTION_IDENTIFIER", "value": collectionIdentifier},
            {"name": "ACCESS_DIR", "value": accessDir},
            {"name": "AWS_SRC_BUCKET", "value": awsSrcBucket},
            {"name": "AWS_DEST_BUCKET", "value": awsDestBucket},
            {"name": "DEST_PREFIX", "value": destPrefix},
            {"name": "DEST_URL", "value": destUrl},
            {"name": "CSV_PATH", "value": csvPath},
            {"name": "CSV_NAME", "value": csvName},
        ],
    }


env = {}
env["jobQueue"] = os.getenv("JOB_QUEUE")
env["jobDefinition"] = os.getenv("JOB_DEFINITION")
env["awsRegion"] = os.getenv("AWS_REGION")
env["srcPrefix"] = os.getenv("SRC_PREFIX")
env["collectionIdentifier"] = os.getenv("COLLECTION_IDENTIFIER")
env["accessDir"] = os.getenv("ACCESS_DIR")
env["awsSrcBucket"] = os.getenv("AWS_SRC_BUCKET")
env["awsDestBucket"] = os.getenv("AWS_DEST_BUCKET")
env["destPrefix"] = os.getenv("DEST_PREFIX")
env["destUrl"] = os.getenv("DEST_URL")
env["csvPath"] = os.getenv("CSV_PATH")
env["csvName"] = os.getenv("CSV_NAME")

# One id shared by every job file of this run, so the Batch jobs they start can
# be found and timed together (the Lambda tags each job with it as "run-id").
# Set RUN_ID to reuse an id on purpose.
runId = os.getenv("RUN_ID") or "{}-{}".format(
    env["collectionIdentifier"], datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
)


# Define path
collectionPath = os.path.join(env["srcPrefix"], env["collectionIdentifier"])
# Define json store
jsonStore = os.path.join(os.getcwd(), "json_files", env["collectionIdentifier"])
# Delete directory if it exists
if os.path.exists(jsonStore) and os.path.isdir(jsonStore):
    shutil.rmtree(jsonStore)

# Create directory for storing the JSON files
os.makedirs(jsonStore)

# Get csvFile.csv
csvFileWPath = os.path.join(env["csvPath"], env["csvName"])
csvFile = os.path.basename(csvFileWPath)
# Just csvFile
csvFileNoExt = os.path.splitext(csvFile)[0]
accessFolders = []

# Generate jobs for each item directory in collection
print("Generating jobs for " + csvFileWPath + " with run id " + runId)
for j in get_matching_s3_keys(env["awsSrcBucket"], os.path.join(collectionPath)):
    # Check if S3 object has "Access" in it
    position = j.find("/Access/")
    # If string contains Access and path already not in accessFolders
    if position >= 0 and os.path.dirname(j) not in accessFolders:
        print(f"Adding access directory: {os.path.dirname(j)}/")
        accessFolders.append(os.path.dirname(j))
        jobName = (
            accessFolders[-1].replace("/", "-").replace(".", "_").replace("-Access", "")
        )
        accessDir = f"{accessFolders[-1]}/"
        with open(jsonStore + "/" + jobName + ".json", "w") as json_file:
            json.dump(
                generate_json(
                    runId,
                    jobName,
                    env["jobQueue"],
                    env["jobDefinition"],
                    env["awsRegion"],
                    env["collectionIdentifier"],
                    accessDir,
                    env["awsSrcBucket"],
                    env["awsDestBucket"],
                    env["destPrefix"],
                    env["destUrl"],
                    env["csvPath"],
                    csvFile,
                ),
                json_file,
            )
