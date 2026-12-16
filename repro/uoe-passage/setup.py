#!/usr/bin/env python3
import json
import os
import random
import sys
import urllib.error
import urllib.parse
import urllib.request
import uuid
from datetime import datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

ECS = os.environ.get("ECS_URL", "http://localhost:3003/api")
EDS = os.environ.get("EDS_URL", "http://localhost:3002/api")
EMAIL = os.environ.get("ECS_EMAIL", "admin@local.test")
PASSWORD = os.environ.get("ECS_PASSWORD", "Admin123!")
QUESTIONS = Path(__file__).with_name("uoe-form-2026.json")
SESSION_MINUTES = int(os.environ.get("SESSION_MINUTES", "120"))
CANDIDATES = int(os.environ.get("CANDIDATES", "1"))


def call(base, method, path, body=None, token=None, raw=None, content_type=None):
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    data = raw
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    elif content_type:
        headers["Content-Type"] = content_type
    request = urllib.request.Request(base + path, data=data, method=method, headers=headers)
    try:
        with urllib.request.urlopen(request, timeout=120) as response:
            payload = json.loads(response.read() or b"{}")
    except urllib.error.HTTPError as error:
        sys.exit(f"{method} {base}{path} failed ({error.code}): {error.read().decode()[:500]}")
    return payload.get("data", payload)


def multipart(field, filename, content):
    boundary = uuid.uuid4().hex
    body = (
        f"--{boundary}\r\nContent-Disposition: form-data; name=\"{field}\"; filename=\"{filename}\"\r\n"
        f"Content-Type: text/csv\r\n\r\n"
    ).encode() + content + f"\r\n--{boundary}--\r\n".encode()
    return body, f"multipart/form-data; boundary={boundary}"


def main():
    if ecs_is_remote():
        sys.exit("This script only sets up a local stack (ECS_URL must point at localhost).")

    tag = uuid.uuid4().hex[:4].upper()
    lagos = ZoneInfo("Africa/Lagos")
    start = (datetime.now(lagos) + timedelta(minutes=2)).replace(second=0, microsecond=0)
    end = start + timedelta(minutes=SESSION_MINUTES)
    if end.date() != start.date():
        sys.exit("The session would run past midnight Lagos time; run this earlier in the day.")
    session_code = f"UOE-REPRO-{tag}"
    centre_code = f"UOE-REPRO-C{tag}"
    start_code = f"UOE{tag}"
    base = random.randint(1000000, 9999999)
    registrations = [f"2026{base}{n}UE" for n in range(CANDIDATES)]

    login = call(ECS, "POST", "/auth/login", {"email": EMAIL, "password": PASSWORD})
    token = login.get("tokens", {}).get("accessToken") or login["accessToken"]

    exam_id = call(ECS, "POST", "/exams", {
        "name": f"UOE passage repro ({tag})",
        "description": "English passage/cloze repro from SIB 2026 EXAM, UOE FORM. Safe to delete.",
        "startDate": start.date().isoformat(),
        "endDate": start.date().isoformat(),
        "format": "SINGLE",
        "deliveryMethod": "WEB_CBT",
        "shuffleMode": "BOTH",
    }, token)["id"]
    call(ECS, "PATCH", f"/exams/{exam_id}/settings", {
        "requireBiometrics": False,
        "startCode": start_code,
        "timeTrapMode": "CUSTOM",
        "customTimeTrapMinutes": SESSION_MINUTES,
    }, token)

    day_id = call(ECS, "POST", f"/exams/{exam_id}/days",
                  {"name": "Day 1", "date": start.date().isoformat(), "isDefault": True}, token)["id"]
    call(ECS, "POST", f"/exams/{exam_id}/days/{day_id}/sessions", {
        "name": "English",
        "code": session_code,
        "startTime": start.strftime("%H:%M"),
        "endTime": end.strftime("%H:%M"),
        "durationInMinutes": SESSION_MINUTES,
        "sortOrder": 1,
    }, token)

    subject_id = call(ECS, "POST", "/subjects", {
        "sessionCode": session_code, "subjectNumber": 1, "code": "UOE", "name": "USE OF ENGLISH",
    }, token)["examSubjectId"]
    call(ECS, "POST", f"/questions/exam-subjects/{subject_id}/import",
         json.loads(QUESTIONS.read_text()), token)

    call(ECS, "POST", "/centres", {
        "sessionCode": session_code, "code": centre_code, "name": f"UOE Repro Centre {tag}",
        "state": "Lagos", "address": "Local repro centre", "capacity": max(CANDIDATES, 10),
    }, token)
    centre_password = call(ECS, "POST", f"/centres/{centre_code}/passwords/generate", None, token)["password"]

    csv = (
        "registrationNumber,firstName,lastName,otherNames,email,phone,gender,dateOfBirth,"
        "stateOfOrigin,seatNumber,sessionCode,centerCode,subjects\n"
        + "".join(
            f"{registration},Repro,Candidate{n + 1},,repro.{tag.lower()}{n}@example.com,"
            f"080{n:08d},FEMALE,2006-01-01,Lagos,A-{n + 1:03},{session_code},{centre_code},1\n"
            for n, registration in enumerate(registrations)
        )
    ).encode()
    body, content_type = multipart("file", "candidates.csv", csv)
    imported = call(ECS, "POST", "/candidates/import", token=token, raw=body, content_type=content_type)
    if imported.get("failed"):
        sys.exit(f"Candidate import failed: {imported}")

    call(ECS, "POST", f"/exams/{exam_id}/publish", None, token)

    call(EDS, "POST", "/exams/download", {"centerCode": centre_code, "password": centre_password})
    admin = call(EDS, "POST", "/auth/admin/login",
                 {"centerCode": centre_code, "password": centre_password})["auth"]["accessToken"]
    call(EDS, "POST", "/operation-codes/download", {}, admin)

    print(f"""
Exam        UOE passage repro ({tag})  [{exam_id}]
Session     {session_code}, {start:%H:%M}-{end:%H:%M} Lagos time
Centre      {centre_code}
Password    {centre_password}   (EDS admin login)
Start code  {start_code}
Candidates  {", ".join(registrations)}
""")


def ecs_is_remote():
    host = urllib.parse.urlparse(ECS).hostname or ""
    return host not in ("localhost", "127.0.0.1")


if __name__ == "__main__":
    main()
