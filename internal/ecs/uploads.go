package ecs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

type CentrePackage struct {
	Exam struct {
		ID string `json:"id"`
	} `json:"exam"`
	ExamDay struct {
		ID string `json:"id"`
	} `json:"examDay"`
	Sessions []struct {
		ID                string `json:"id"`
		SessionCenterID   string `json:"sessionCenterId"`
		Code              string `json:"code"`
		DurationInMinutes int    `json:"durationInMinutes"`
		ContentVersion    int    `json:"contentVersion"`
	} `json:"sessions"`
	Subjects   []PackageSubject   `json:"subjects"`
	Candidates []PackageCandidate `json:"candidates"`
}

type PackageSubject struct {
	ID        string `json:"id"`
	Questions []struct {
		ID              string `json:"id"`
		DeliveryVisible *bool  `json:"deliveryVisible"`
		QuestionPayload struct {
			Options []struct {
				ID string `json:"id"`
			} `json:"options"`
		} `json:"questionPayload"`
	} `json:"questions"`
}

type PackageCandidate struct {
	ID                 string `json:"id"`
	SessionID          string `json:"sessionId"`
	RegistrationNumber string `json:"registrationNumber"`
	Subjects           []struct {
		ExamSubjectID string `json:"examSubjectId"`
	} `json:"subjects"`
}

type UploadManifest struct {
	SourceServerTime      string         `json:"sourceServerTime"`
	Center                map[string]any `json:"center"`
	Exam                  map[string]any `json:"exam"`
	Session               map[string]any `json:"session"`
	CandidateCount        int            `json:"candidateCount"`
	PackageCandidateCount int            `json:"packageCandidateCount"`
	Parts                 []ManifestPart `json:"parts"`
}

type ManifestPart struct {
	Index          int    `json:"index"`
	SHA256         string `json:"sha256"`
	Size           int    `json:"size"`
	CandidateCount int    `json:"candidateCount"`
}

type UploadStatus struct {
	Status     string `json:"status"`
	Final      bool   `json:"final"`
	Error      string `json:"error"`
	Candidates struct {
		Package  int `json:"package"`
		Accepted int `json:"accepted"`
		Rejected int `json:"rejected"`
	} `json:"candidates"`
	PackageStatus string `json:"packageStatus"`
	Grading       *struct {
		Status              string `json:"status"`
		TotalCandidates     int    `json:"totalCandidates"`
		ProcessedCandidates int    `json:"processedCandidates"`
		Error               string `json:"error"`
	} `json:"grading"`
}

func (c *Client) DownloadCentre(ctx context.Context, code, password string) (*CentrePackage, error) {
	var out CentrePackage
	_, err := c.auth.JSON(ctx, "ecs.centre.download", http.MethodPost, "/exams/download", map[string]string{"centerCode": code, "password": password}, &out)
	return &out, err
}

func (c *Client) RegisterUpload(ctx context.Context, code, password, syncPackageID, revision string, manifest UploadManifest) error {
	body, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	_, err = c.auth.Send(ctx, "ecs.upload.register", http.MethodPut, revisionPath(syncPackageID, revision), "application/json", body, centreHeaders(code, password), nil)
	return err
}

func (c *Client) PutPart(ctx context.Context, code, password, syncPackageID, revision string, index int, gzipped []byte) error {
	path := fmt.Sprintf("%s/parts/%d", revisionPath(syncPackageID, revision), index)
	_, err := c.auth.Send(ctx, "ecs.upload.part", http.MethodPut, path, "application/octet-stream", gzipped, centreHeaders(code, password), nil)
	return err
}

func (c *Client) UploadStatus(ctx context.Context, code, password, syncPackageID, revision string) (UploadStatus, error) {
	var out UploadStatus
	_, err := c.auth.Send(ctx, "ecs.upload.status", http.MethodGet, revisionPath(syncPackageID, revision), "", nil, centreHeaders(code, password), &out)
	return out, err
}

func centreHeaders(code, password string) http.Header {
	return http.Header{"X-Center-Code": {code}, "X-Center-Password": {password}}
}

func revisionPath(syncPackageID, revision string) string {
	return "/submissions/packages/" + url.PathEscape(syncPackageID) + "/revisions/" + url.PathEscape(revision)
}

func NewRevision() string {
	return randomID()
}
