package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"

	"github.com/ekotlikoff/gofit/internal/model"
)

const maxWorkoutBodyBytes = 4096

type UserSession struct {
	Username      string        `json:"username"`
	DoneForTheDay bool          `json:"doneForTheDay"`
	Workout       model.Workout `json:"workout"`
	WorkoutDay    string        `json:"workoutDay"`
}

// GetUser creates a user object for an authenticated user
func GetUser(username string) UserSession {
	return UserSession{Username: username}
}

// SetQuiet logging
func SetQuiet() {
	log.SetOutput(io.Discard)
}

func makeWorkoutUpdateHandler() http.Handler {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			session := GetSession(w, r)
			if session == nil {
				return
			}
			if session.Workout.Done >= len(session.Workout.Movements) {
				session.DoneForTheDay = true
				return
			}
			session.Workout.Done++
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
	return http.HandlerFunc(handler)
}

func makeFetchWorkoutHandler() http.Handler {
	handler := func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			session := GetSession(w, r)
			if session == nil {
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxWorkoutBodyBytes)
			var workoutDay string
			if err := json.NewDecoder(r.Body).Decode(&workoutDay); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			workout := model.MakeWorkout()
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(workout); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			session.Workout = workout
			session.DoneForTheDay = false
			session.WorkoutDay = workoutDay
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
	return http.HandlerFunc(handler)
}

