package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/joho/godotenv"
	"golang.org/x/crypto/bcrypt"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type User struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Age       int    `json:"age"`
	AvatarURL string `json:"avatar_url"`
	Phone     string `json:"phone"`
}

type registerUser struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Age       int    `json:"age"`
	Password  string `json:"password"`
	AvatarURL string `json:"avatar_url"`
}

type loginUser struct {
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Password string `json:"password"`
}

type loginResponse struct {
	Message string `json:"message"`
	Token   string `json:"token"`
	User    User   `json:"user"`
}

type app struct {
	db        *sql.DB
	jwtSecret string
}

func main() {
	godotenv.Load()
	dsn := os.Getenv("DATABASE_URL")
	jwtSecret := os.Getenv("JWT_SECRET")
	allowedOrigin := os.Getenv("ALLOWED_ORIGIN")
	port := os.Getenv("PORT")

	if jwtSecret == "" {
		log.Fatal("JWT_SECRET environment variable is not set")
	}
	if dsn == "" {
		log.Fatal("DATABASE_URL environment variable is not set")
	}
	if allowedOrigin == "" {
		log.Fatal("ALLOWED_ORIGIN environment variable is not set")
	}
	if port == "" {
		port = "8000"
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal("Connection to postgress failed: ", err)
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	db.SetConnMaxLifetime(5 * time.Minute)

	err = db.Ping()
	if err != nil {
		log.Fatal("DATABASE CONNECTION FAILED: ", err)
	} else {
		log.Println("DATABASE CONNECTION SUCCESSFUL")
	}

	a := &app{db: db, jwtSecret: jwtSecret}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/user/register", a.userRegistration)
	mux.HandleFunc("POST /api/v1/user/login", a.userLoginHandler)
	mux.HandleFunc("GET /api/v1/users", a.isAuthenticated(a.usersListHandler))
	mux.HandleFunc("GET /api/v1/dashboard", a.isAuthenticated(a.dashboardHandler))
	mux.HandleFunc("POST /api/v1/notes", a.isAuthenticated(a.notesCreateHandler))
	mux.HandleFunc("GET /api/v1/notes", a.isAuthenticated(a.notesListHandler))
	mux.HandleFunc("GET /api/v1/notes/{id}", a.isAuthenticated(a.noteDetailHandler))
	mux.HandleFunc("PUT /api/v1/notes/{id}", a.isAuthenticated(a.noteUpdateHandler))
	mux.HandleFunc("DELETE /api/v1/notes/{id}", a.isAuthenticated(a.noteDeleteHandler))
	mux.HandleFunc("PATCH /api/v1/notes/{id}/complete", a.isAuthenticated(a.noteCompleteHandler))
	mux.HandleFunc("POST /api/v1/notes/{id}/payments", a.isAuthenticated(a.notePaymentCreateHandler))
	mux.HandleFunc("GET /api/v1/notes/{id}/image", a.isAuthenticated(a.noteImageHandler))

	handler := withCORS(allowedOrigin, mux)
	log.Printf("listening on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, handler))
}

// user register api
func (a *app) userRegistration(w http.ResponseWriter, r *http.Request) {
	var user registerUser
	err := json.NewDecoder(r.Body).Decode(&user)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if user.Email == "" || user.Password == "" || user.Phone == "" || user.Name == "" {
		http.Error(w, "Email, password, phone, and name are required", http.StatusBadRequest)
		return
	}
	hashedpassword, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)
	if err != nil {
		http.Error(w, "The password is not valid: ", http.StatusBadRequest)
		return
	}

	var (
		id        int64
		createdAt time.Time
	)
	err = a.db.QueryRowContext(r.Context(),
		`INSERT INTO users (name, email, phone, password_hash, age, avatar_url)
	 VALUES ($1, $2, $3, $4, $5, $6)
	 RETURNING id, created_at`,
		user.Name, user.Email, user.Phone, string(hashedpassword), user.Age, user.AvatarURL,
	).Scan(&id, &createdAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			http.Error(w, "Email already exists", http.StatusConflict)
			return
		}
		log.Printf("register user: %v", err)
		http.Error(w, "Failed to register user", http.StatusInternalServerError)
		return
	}

	u := User{
		ID:        int(id),
		Name:      user.Name,
		Email:     user.Email,
		Phone:     user.Phone,
		Age:       user.Age,
		AvatarURL: user.AvatarURL,
	}

	tokenString, err := generateJwtToken(u.ID, a.jwtSecret)
	if err != nil {
		log.Printf("generate token: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(loginResponse{
		Message: "User registered successfully",
		Token:   tokenString,
		User:    u,
	})
}

// users list api
func (a *app) usersListHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, name, email, phone, age, avatar_url FROM users`)
	if err != nil {
		http.Error(w, "User Fetching Failed", http.StatusInternalServerError)
		return
	}
	var users []User
	for rows.Next() {
		var user User
		err := rows.Scan(&user.ID, &user.Name, &user.Email, &user.Phone, &user.Age, &user.AvatarURL)
		if err = rows.Err(); err != nil {
			log.Printf("Row fetching failed: %v", err)
			http.Error(w, "User Fetching Failed", http.StatusInternalServerError)
			return
		}
		users = append(users, user)
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(users)
}

// login api

func (a *app) userLoginHandler(w http.ResponseWriter, r *http.Request) {
	var user loginUser
	err := json.NewDecoder(r.Body).Decode(&user)
	if err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if user.Email == "" && user.Phone == "" || user.Password == "" {
		http.Error(w, "Login email/phone and password is required", http.StatusBadRequest)
		return
	}
	var (
		storedPassword string
		u              User
	)
	err = a.db.QueryRowContext(r.Context(), `SELECT password_hash, name, phone, email, avatar_url, age, id FROM users 
	WHERE email=$1 or phone=$2`, user.Email, user.Phone).Scan(
		&storedPassword, &u.Name, &u.Phone, &u.Email, &u.AvatarURL, &u.Age, &u.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "User not found", http.StatusNotFound)
			return
		}
		log.Printf("Error fetching user: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	err = bcrypt.CompareHashAndPassword([]byte(storedPassword), []byte(user.Password))
	if err != nil {
		http.Error(w, "Invalid password", http.StatusUnauthorized)
		return
	}

	tokenString, err := generateJwtToken(u.ID, a.jwtSecret)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Authorization", "Bearer "+tokenString)
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(loginResponse{
		Message: "User logged in successfully",
		Token:   tokenString,
		User:    u,
	})
}
