package datagen

import "fmt"

// ClaimValues are what a person types into the web page's form for a scenario's claim, as its
// claim form prints them, and the packet's files in the order to pick them: the order the
// upload client sends them, which names the bills B1, B2 and so on.
type ClaimValues struct {
	Scenario           string   `json:"scenario"`
	MemberID           string   `json:"memberId"`
	AdmittedOn         string   `json:"admittedOn"`
	DischargedOn       string   `json:"dischargedOn"`
	HospitalName       string   `json:"hospitalName"`
	ClaimedAmountPaise int64    `json:"claimedAmountPaise"`
	ClaimedAmount      string   `json:"claimedAmount"` // rupees with two decimals, as the form takes them
	Files              []string `json:"files"`
}

// ClaimValuesOf reads a rendered packet's create-claim values: the same member, dates, hospital
// and amount the upload client sends (ClaimFieldsOf).
func ClaimValuesOf(s Spec, p Packet) (ClaimValues, error) {
	f, err := ClaimFieldsOf(s, p.Truth)
	if err != nil {
		return ClaimValues{}, err
	}
	if f.ClaimedPaise < 0 {
		return ClaimValues{}, fmt.Errorf("%s claims a negative amount", s.ID)
	}
	v := ClaimValues{
		Scenario: s.ID, MemberID: MemberID(s.ID).String(), AdmittedOn: f.Admitted, DischargedOn: f.Discharged,
		HospitalName: s.Hospital.Name, ClaimedAmountPaise: f.ClaimedPaise, ClaimedAmount: Rupees(f.ClaimedPaise),
		Files: make([]string, 0, len(p.Files)),
	}
	for _, file := range p.Files {
		v.Files = append(v.Files, file.Name)
	}
	return v, nil
}

// Rupees writes a non-negative amount of paise as rupees with two decimals, in integers only:
// 13708800 is "137088.00".
func Rupees(paise int64) string { return fmt.Sprintf("%d.%02d", paise/100, paise%100) }
