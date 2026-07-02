package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"
	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadThumbnail(w http.ResponseWriter, r *http.Request) {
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

	fmt.Println("uploading thumbnail for video", videoID, "by user", userID)

	// get thumbnail
	const maxMemory = 10 << 20
	r.ParseMultipartForm(maxMemory)

	file, header, err := r.FormFile("thumbnail")
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Couldn't get thumbnail from form", err)
		return
	}
	defer file.Close()

	// save thumbnail to disk
	mediaType := header.Header.Get("Content-Type")
	mediaType, _, err = mime.ParseMediaType(mediaType)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Couldn't get thumbnail extension from media type", err)
		return
	} else if !(mediaType == "image/jpeg" || mediaType == "image/png") {
		respondWithError(w, http.StatusUnsupportedMediaType, "Invalid image type", err)
		return
	}

	extensions, err := mime.ExtensionsByType(mediaType)
	if err != nil || len(extensions) == 0 {
		respondWithError(w, http.StatusInternalServerError, "Couldn't get thumbnail extension from media type", err)
		return
	}

	destinationName := fmt.Sprintf("%s%s", randomName(), extensions[0])
	destinationFile, err := os.Create(filepath.Join(cfg.assetsRoot, destinationName))
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Couldn't save thumbnail", err)
		return
	}

	_, err = io.Copy(destinationFile, file)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Couldn't save thumbnail", err)
		return
	}

	thumbnailURL := fmt.Sprintf("http://localhost:%s/assets/%s", cfg.port, destinationName)

	video.ThumbnailURL = &thumbnailURL
	err = cfg.db.UpdateVideo(video)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Could not update video thumbnail", err)
		return
	}

	respondWithJSON(w, http.StatusOK, struct{}{})
}

func randomName() string {
	key := make([]byte, 32)
	rand.Read(key)
	return base64.RawURLEncoding.EncodeToString(key)
}
