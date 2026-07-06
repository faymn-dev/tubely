package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadVideo(w http.ResponseWriter, r *http.Request) {
	videoIDString := r.PathValue("videoID")
	videoID, err := uuid.Parse(videoIDString)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid ID", err)
		return
	}

	token, err := auth.GetBearerToken(r.Header)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't find JWT", err)
		return
	}

	userID, err := auth.ValidateJWT(token, cfg.jwtSecret)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't validate JWT", err)
		return
	}

	// get existing video
	video, err := cfg.db.GetVideo(videoID)
	if err != nil && errors.Is(err, sql.ErrNoRows) {
		respondWithError(w, http.StatusNotFound, "Could not find video", err)
		return
	} else if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Database query to retrieve video failed", err)
		return
	} else if video.UserID != userID {
		respondWithError(w, http.StatusUnauthorized, "Video does not belong to you", err)
		return
	}

	fmt.Println("uploading video", videoID, "by user", userID)

	const maxMemory = 10 << 30
	r.ParseMultipartForm(maxMemory)

	file, header, err := r.FormFile("video")
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Couldn't get thumbnail from form", err)
		return
	}
	defer file.Close()

	mediaType := header.Header.Get("Content-Type")
	mediaType, _, err = mime.ParseMediaType(mediaType)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Couldn't get video extension from media type", err)
		return
	} else if !(mediaType == "video/mp4") {
		respondWithError(w, http.StatusUnsupportedMediaType, "Invalid image type", err)
		return
	}

	tempFileName := fmt.Sprintf("%s.mp4", randomName())
	tempFile, err := os.CreateTemp("", tempFileName)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to create temporary file", err)
		return
	}
	defer os.Remove(tempFile.Name())
	defer tempFile.Close()

	_, err = io.Copy(tempFile, file)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to save temporary file", err)
		return
	}

	_, err = tempFile.Seek(0, io.SeekStart)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to reset temporary file", err)
		return
	}

	aspectRatio, err := getVideoAspectRatio(r.Context(), tempFile.Name())
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to get video aspect ratio", err)
		return
	}

	faststartTempFile, err := processVideoForFastStart(r.Context(), tempFile.Name())
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to process video for fast startup", err)
		return
	}
	defer os.Remove(faststartTempFile.Name())
	defer faststartTempFile.Close()

	videoKey := fmt.Sprintf("%s/%s", aspectRatio, tempFileName)
	_, err = cfg.s3Client.PutObject(r.Context(), new(s3.PutObjectInput{
		Bucket:      new(cfg.s3Bucket),
		Key:         &videoKey,
		Body:        faststartTempFile,
		ContentType: new("video/mp4"),
	}))
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to upload video", err)
		return
	}

	// tubely-private-bucket,portrait/randomName.mp4
	video.VideoURL = new(fmt.Sprintf("https://%s/%s", cfg.s3CfDistribution, videoKey))
	err = cfg.db.UpdateVideo(video)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Failed to upload video", err)
		return
	}

	respondWithJSON(w, http.StatusOK, struct{}{})
}

func processVideoForFastStart(ctx context.Context, filePath string) (*os.File, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	processingFilePath := fmt.Sprintf("%s.processing", filePath)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-i", filePath, "-c", "copy", "-movflags", "faststart", "-f", "mp4", processingFilePath)
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	file, err := os.Open(processingFilePath)
	if err != nil {
		return nil, err
	}

	return file, nil
}

// is the orientation of a video landscape, portrait, or something else
func getVideoAspectRatio(ctx context.Context, filePath string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-print_format", "json", "-show_streams", filePath)
	cmdOutput, err := cmd.Output()
	if err != nil {
		return "", err
	}

	type Output struct {
		Streams []struct {
			Width  int
			Height int
		}
	}

	var output Output
	if err := json.Unmarshal(cmdOutput, &output); err != nil {
		return "", err
	} else if len(output.Streams) == 0 {
		return "", errors.New("no valid video streams found")
	}

	aspectRatio := float64(output.Streams[0].Width) / float64(output.Streams[0].Height)
	if almostEqual(aspectRatio, 16.0/9) {
		return "landscape", nil
	} else if almostEqual(aspectRatio, 9.0/16.0) {
		return "portrait", nil
	}
	return "other", nil
}

func almostEqual(a float64, b float64) bool {
	return math.Abs(a-b) < 0.01
}
