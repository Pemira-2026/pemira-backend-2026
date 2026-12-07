// Command dpt-verify memvalidasi berkas CSV Daftar Pemilih Tetap (DPT)
// SEBELUM diimpor ke database produksi.
//
// Tool ini sengaja TIDAK terhubung ke database dan TIDAK mencetak data
// pribadi secara utuh (NIM & email disamarkan). Gunanya adalah memastikan
// berkas DPT final aman diimpor tanpa satu pun baris yang ditolak diam-diam.
//
// Karena memakai service.ParseDPTCSV yang sama dengan importer produksi,
// hasil validasi ini selalu identik dengan apa yang akan terjadi saat import.
//
// Pemakaian:
//
//	go run ./cmd/dpt-verify <path/berkas-dpt.csv>
//
// Kode keluar: 0 = aman diimpor, 1 = ada masalah blocking.
package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"pemira-backend/internal/service"
)

// defaultCampusDomain adalah domain email kampus yang dipakai bila tidak
// ada override dari flag -domain atau env CAMPUS_EMAIL_DOMAIN.
const defaultCampusDomain = "stu.pnj.ac.id"

func main() {
	// Domain kampus yang diizinkan. Boleh dioverride lewat flag -domain
	// atau env CAMPUS_EMAIL_DOMAIN agar sama persis dengan konfigurasi
	// backend saat production.
	campusDomain := strings.ToLower(strings.TrimSpace(os.Getenv("CAMPUS_EMAIL_DOMAIN")))
	if campusDomain == "" {
		campusDomain = defaultCampusDomain
	}
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		if args[i] == "-domain" || args[i] == "--domain" {
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "Flag -domain butuh nilai, contoh: -domain stu.pnj.ac.id")
				os.Exit(2)
			}
			campusDomain = strings.ToLower(strings.TrimSpace(args[i+1]))
			args = append(args[:i], args[i+2:]...)
			i--
		}
	}
	if campusDomain == "" {
		campusDomain = defaultCampusDomain
	}

	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "Pakai: dpt-verify [-domain stu.pnj.ac.id] <path/berkas-dpt.csv>")
		os.Exit(2)
	}

	path := args[0]
	file, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal membuka berkas %s: %v\n", path, err)
		os.Exit(2)
	}
	defer file.Close()

	records, err := service.ParseDPTCSV(file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal mem-parse CSV: %v\n", err)
		os.Exit(2)
	}

	fmt.Printf("Berkas  : %s\n", path)
	fmt.Printf("Baris   : %d pemilih terbaca\n\n", len(records))

	if len(records) == 0 {
		fmt.Println("HASIL   : GAGAL - berkas tidak berisi data pemilih.")
		os.Exit(1)
	}

	var problems []string

	// --- Duplikat & kekosongan -------------------------------------------
	dupNIM := map[string]int{}
	dupEmail := map[string]int{}
	emptyNIM, emptyName, emptyEmail := 0, 0, 0
	majors := map[string]int{}
	generations := map[int]int{}
	domains := map[string]int{}
	outsideCampus := 0

	for _, r := range records {
		if r.NIM == "" {
			emptyNIM++
		} else {
			dupNIM[r.NIM]++
		}
		if r.Name == "" {
			emptyName++
		}
		email := strings.ToLower(strings.TrimSpace(r.Email))
		if email == "" {
			emptyEmail++
		} else {
			dupEmail[email]++
			domain := email
			if idx := strings.LastIndex(email, "@"); idx >= 0 {
				domain = email[idx+1:]
			}
			domains[domain]++
			if domain != campusDomain {
				outsideCampus++
			}
		}
		majors[r.Major]++
		generations[r.Generation]++
	}

	var dupNIMList, dupEmailList []string
	for nim, c := range dupNIM {
		if c > 1 {
			dupNIMList = append(dupNIMList, fmt.Sprintf("%s (x%d)", maskNIM(nim), c))
		}
	}
	for email, c := range dupEmail {
		if c > 1 {
			dupEmailList = append(dupEmailList, fmt.Sprintf("%s (x%d)", maskEmail(email), c))
		}
	}
	sort.Strings(dupNIMList)
	sort.Strings(dupEmailList)

	if emptyNIM > 0 {
		problems = append(problems, fmt.Sprintf("%d baris tanpa NIM", emptyNIM))
	}
	if emptyName > 0 {
		problems = append(problems, fmt.Sprintf("%d baris tanpa nama", emptyName))
	}
	if emptyEmail > 0 {
		problems = append(problems, fmt.Sprintf("%d baris tanpa email", emptyEmail))
	}
	if len(dupNIMList) > 0 {
		problems = append(problems, fmt.Sprintf("%d NIM duplikat", len(dupNIMList)))
	}
	if len(dupEmailList) > 0 {
		problems = append(problems, fmt.Sprintf("%d email duplikat", len(dupEmailList)))
	}
	if outsideCampus > 0 {
		problems = append(problems, fmt.Sprintf("%d email di luar domain kampus (%s)", outsideCampus, campusDomain))
	}

	// --- Laporan ----------------------------------------------------------
	fmt.Println("Rincian:")
	fmt.Printf("  NIM kosong        : %d\n", emptyNIM)
	fmt.Printf("  Nama kosong       : %d\n", emptyName)
	fmt.Printf("  Email kosong      : %d\n", emptyEmail)
	fmt.Printf("  NIM duplikat      : %d\n", len(dupNIMList))
	fmt.Printf("  Email duplikat    : %d\n", len(dupEmailList))
	fmt.Printf("  Jurusan berbeda  : %d\n", len(majors))
	fmt.Printf("  Angkatan berbeda  : %d\n", len(generations))
	fmt.Printf("  Domain kampus    : %s\n", campusDomain)
	fmt.Printf("  Di luar domain   : %d\n", outsideCampus)
	if len(domains) > 0 {
		fmt.Println("  Distribusi domain email:")
		type domCount struct {
			domain string
			count  int
		}
		list := make([]domCount, 0, len(domains))
		for d, c := range domains {
			list = append(list, domCount{domain: d, count: c})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].count != list[j].count {
				return list[i].count > list[j].count
			}
			return list[i].domain < list[j].domain
		})
		for _, d := range list {
			fmt.Printf("    %-40s %d\n", d.domain, d.count)
		}
	}

	if len(dupNIMList) > 0 {
		fmt.Printf("\nContoh NIM duplikat (disamarkan):\n")
		for i, d := range dupNIMList {
			if i >= 10 {
				fmt.Printf("  ... dan %d lainnya\n", len(dupNIMList)-10)
				break
			}
			fmt.Printf("  %s\n", d)
		}
	}
	if len(dupEmailList) > 0 {
		fmt.Printf("\nContoh email duplikat (disamarkan):\n")
		for i, d := range dupEmailList {
			if i >= 10 {
				fmt.Printf("  ... dan %d lainnya\n", len(dupEmailList)-10)
				break
			}
			fmt.Printf("  %s\n", d)
		}
	}

	if len(problems) > 0 {
		fmt.Printf("\nHASIL   : GAGAL - %d masalah blocking:\n", len(problems))
		for _, p := range problems {
			fmt.Printf("  - %s\n", p)
		}
		os.Exit(1)
	}

	fmt.Printf("\nHASIL   : AMAN DIIMPOR (%d pemilih, tanpa duplikat/kosong).\n", len(records))
}

// maskNIM menyamarkan NIM dengan menyisakan 4 digit terakhir.
func maskNIM(nim string) string {
	if len(nim) <= 4 {
		return strings.Repeat("*", len(nim))
	}
	return strings.Repeat("*", len(nim)-4) + nim[len(nim)-4:]
}

// maskEmail menyamarkan bagian lokal email, menyisakan domain kampus.
func maskEmail(email string) string {
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 {
		return maskNIM(email)
	}
	local := parts[0]
	if len(local) <= 2 {
		return strings.Repeat("*", len(local)) + "@" + parts[1]
	}
	return local[:2] + strings.Repeat("*", len(local)-2) + "@" + parts[1]
}
