package sim

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	femaleNames = []string{"Adaeze", "Chiamaka", "Ngozi", "Ifeoma", "Funmilayo", "Aisha", "Zainab", "Temitope", "Oluwaseun",
		"Blessing", "Esther", "Hauwa", "Amina", "Yetunde", "Nkechi", "Halima", "Folake", "Chinonso", "Bisola", "Damilola"}
	maleNames = []string{"Chukwuemeka", "Ibrahim", "Oluwatobi", "Emeka", "Musa", "Tunde", "Ikechukwu", "Abdullahi", "Segun",
		"Uche", "Yusuf", "Babatunde", "Obinna", "Sani", "Kelechi", "Femi", "Aliyu", "Chidi", "Kayode", "Usman"}
	surnames = []string{"Okafor", "Adeyemi", "Bello", "Nwosu", "Ogunleye", "Abubakar", "Eze", "Balogun", "Okonkwo",
		"Mohammed", "Afolabi", "Chukwu", "Danjuma", "Olawale", "Obi", "Lawal", "Nnamdi", "Adebayo", "Ibe", "Garba",
		"Akinola", "Umeh", "Salisu", "Ojo", "Anyanwu"}
	states = []string{"Abia", "Lagos", "Oyo", "Kano", "Enugu", "Anambra", "Ogun", "Kaduna", "Imo", "Ondo", "Osun",
		"Kwara", "Delta", "Edo", "Rivers", "Benue", "Plateau", "Niger", "Ekiti", "Kogi"}
)

type RosterSession struct {
	Code     string
	Subjects map[string]int
}

type Combination struct {
	Papers []string
	Share  float64
}

type RosterInput struct {
	Centres      []string
	PerCentre    int
	Sessions     []RosterSession
	Combinations []Combination
	SerialBase   int
	Seed         int64
}

type Candidate struct {
	RegistrationNumber string
	FirstName          string
	LastName           string
	OtherNames         string
	Email              string
	Phone              string
	Gender             string
	DateOfBirth        string
	StateOfOrigin      string
	SeatNumber         string
	SessionCode        string
	CentreCode         string
	Subjects           string
	Seat               int
}

func BuildRoster(input RosterInput) []Candidate {
	random := rand.New(rand.NewPCG(uint64(input.Seed), 2026))
	pick := func(list []string) string { return list[random.IntN(len(list))] }
	year := time.Now().Year()

	var roster []Candidate
	serial := input.SerialBase
	for _, centre := range input.Centres {
		seats := make([]int, len(input.Sessions))
		for range input.PerCentre {
			serial++
			gender, names := "FEMALE", femaleNames
			if random.Float64() < 0.5 {
				gender, names = "MALE", maleNames
			}
			first, last := pick(names), pick(surnames)
			combination := pickCombination(random, input.Combinations)
			registration := RegistrationNumber(year, serial)
			birth := time.Date(year-20+random.IntN(3), time.Month(1+random.IntN(12)), 1+random.IntN(28), 0, 0, 0, 0, time.UTC)
			person := Candidate{
				RegistrationNumber: registration,
				FirstName:          first,
				LastName:           last,
				OtherNames:         pick(names),
				Email:              strings.ToLower(fmt.Sprintf("%s.%s.%s@example.com", first, last, registration[len(registration)-6:])),
				Phone:              fmt.Sprintf("080%08d", (30000000+serial)%100000000),
				Gender:             gender,
				DateOfBirth:        birth.Format("2006-01-02"),
				StateOfOrigin:      pick(states),
				CentreCode:         centre,
			}
			for i, session := range input.Sessions {
				subjects := subjectsFor(session, combination.Papers)
				if subjects == "" {
					continue
				}
				seats[i]++
				sitting := person
				sitting.SessionCode = session.Code
				sitting.Subjects = subjects
				sitting.Seat = seats[i]
				sitting.SeatNumber = fmt.Sprintf("A-%03d", seats[i])
				roster = append(roster, sitting)
			}
		}
	}
	return roster
}

func RegistrationNumber(year, serial int) string {
	digits := fmt.Sprintf("%d%08d", year, serial)
	value, _ := new(big.Int).SetString(digits, 10)
	check := int(new(big.Int).Mod(value, big.NewInt(676)).Int64())
	return digits + string(rune('A'+check/26)) + string(rune('A'+check%26))
}

func pickCombination(random *rand.Rand, combinations []Combination) Combination {
	total := 0.0
	for _, combination := range combinations {
		total += combination.Share
	}
	roll := random.Float64() * total
	for _, combination := range combinations {
		roll -= combination.Share
		if roll < 0 {
			return combination
		}
	}
	return combinations[len(combinations)-1]
}

func subjectsFor(session RosterSession, papers []string) string {
	var numbers []int
	for _, code := range papers {
		if number, ok := session.Subjects[code]; ok {
			numbers = append(numbers, number)
		}
	}
	sort.Ints(numbers)
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = strconv.Itoa(number)
	}
	return strings.Join(parts, "|")
}

var csvColumns = []string{"registrationNumber", "firstName", "lastName", "otherNames", "email", "phone", "gender",
	"dateOfBirth", "stateOfOrigin", "seatNumber", "sessionCode", "centerCode", "subjects"}

func RosterCSV(roster []Candidate) []byte {
	var b strings.Builder
	b.WriteString(strings.Join(csvColumns, ",") + "\n")
	for _, c := range roster {
		row := []string{c.RegistrationNumber, c.FirstName, c.LastName, c.OtherNames, c.Email, c.Phone, c.Gender,
			c.DateOfBirth, c.StateOfOrigin, c.SeatNumber, c.SessionCode, c.CentreCode, c.Subjects}
		b.WriteString(strings.Join(row, ",") + "\n")
	}
	return []byte(b.String())
}
