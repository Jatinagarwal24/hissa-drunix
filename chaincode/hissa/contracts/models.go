package contracts

// All monetary amounts are int64 paise. Participation units are 1 unit per
// rupee of principal, so unit arithmetic never needs fractions.

// Object type prefixes for composite keys.
const (
	typeCLA        = "CLA"
	typeLoan       = "LOAN"
	typeBalance    = "BAL"
	typeEscrow     = "ESCROW"
	typeCollection = "COLL"
	typeSettlement = "SETTLE"
	typeClass      = "CLASS"
	typeTransfer   = "TLE"
	typeDLG        = "DLG"
	typeRTGS       = "RTGS"
)

// RBI Co-Lending Directions 2025: each lender must retain at least 10% of
// every loan on its own books. Enforced at origination and on every transfer.
const minRetentionBps = 1000

const bpsDenominator = 10000

// CLA is the public, enforceable part of a co-lending master agreement.
// Commercial terms beyond these fields live in the per-pair private data
// collection; TermsHash anchors them to the shared channel.
type CLA struct {
	DocType             string   `json:"docType"`
	ID                  string   `json:"id"`
	OriginatorMSP       string   `json:"originatorMSP"`
	PartnerMSP          string   `json:"partnerMSP"`
	EscrowMSP           string   `json:"escrowMSP"`
	OriginatorShareBps  int64    `json:"originatorShareBps"`
	AnnualRateBps       int64    `json:"annualRateBps"`
	ServicingFeeBps     int64    `json:"servicingFeeBps"`
	DLGCapBps           int64    `json:"dlgCapBps"`
	EscrowAccountRef    string   `json:"escrowAccountRef"`
	WaterfallOrder      []string `json:"waterfallOrder"`
	Status              string   `json:"status"`
	TermsHash           string   `json:"termsHash"`
	TotalDisbursedPaise int64    `json:"totalDisbursedPaise"`
	CreatedAt           string   `json:"createdAt"`
}

// CLAPrivateTerms is stored only in the per-pair private data collection.
type CLAPrivateTerms struct {
	CLAID            string `json:"claID"`
	OriginatorYield  string `json:"originatorYield"`
	PartnerYield     string `json:"partnerYield"`
	FeeSchedule      string `json:"feeSchedule"`
	DLGCollateralRef string `json:"dlgCollateralRef"`
	Notes            string `json:"notes"`
}

// Loan carries no borrower PII: ID is a caller-supplied hashed reference.
type Loan struct {
	DocType          string `json:"docType"`
	ID               string `json:"id"`
	CLAID            string `json:"claID"`
	PrincipalPaise   int64  `json:"principalPaise"`
	OutstandingPaise int64  `json:"outstandingPaise"`
	EMIPaise         int64  `json:"emiPaise"`
	AnnualRateBps    int64  `json:"annualRateBps"`
	TotalUnits       int64  `json:"totalUnits"`
	DisbursedAt      string `json:"disbursedAt"`
	NextDueDate      string `json:"nextDueDate"`
	Status           string `json:"status"`
}

// Balance is one holder's participation units in one loan.
type Balance struct {
	DocType string `json:"docType"`
	LoanID  string `json:"loanID"`
	MSP     string `json:"msp"`
	Units   int64  `json:"units"`
}

// EscrowAccount is the tokenised per-loan escrow ledger.
type EscrowAccount struct {
	DocType      string `json:"docType"`
	LoanID       string `json:"loanID"`
	BalancePaise int64  `json:"balancePaise"`
	UpdatedAt    string `json:"updatedAt"`
}

// Collection is one inbound UPI AutoPay / NACH credit into escrow.
type Collection struct {
	DocType     string `json:"docType"`
	LoanID      string `json:"loanID"`
	UTR         string `json:"utr"`
	AmountPaise int64  `json:"amountPaise"`
	Source      string `json:"source"`
	ReceivedAt  string `json:"receivedAt"`
	Settled     bool   `json:"settled"`
}

// Allocation is one lender's slice of one settled collection.
type Allocation struct {
	MSP            string `json:"msp"`
	FeePaise       int64  `json:"feePaise"`
	InterestPaise  int64  `json:"interestPaise"`
	PrincipalPaise int64  `json:"principalPaise"`
	TotalPaise     int64  `json:"totalPaise"`
}

// Settlement is the immutable record of one waterfall execution.
type Settlement struct {
	DocType              string       `json:"docType"`
	LoanID               string       `json:"loanID"`
	UTR                  string       `json:"utr"`
	CollectedPaise       int64        `json:"collectedPaise"`
	FeePaise             int64        `json:"feePaise"`
	InterestPaise        int64        `json:"interestPaise"`
	PrincipalPaise       int64        `json:"principalPaise"`
	UnappliedPaise       int64        `json:"unappliedPaise"`
	Allocations          []Allocation `json:"allocations"`
	OutstandingAfter     int64        `json:"outstandingAfter"`
	SettledAt            string       `json:"settledAt"`
	ValueDate            string       `json:"valueDate"`
	WaterfallOrderApplied []string    `json:"waterfallOrderApplied"`
}

// RTGSNet accumulates one netted payout per lender per value date.
type RTGSNet struct {
	DocType     string `json:"docType"`
	ValueDate   string `json:"valueDate"`
	MSP         string `json:"msp"`
	AmountPaise int64  `json:"amountPaise"`
}

// Classification is the single shared SMA/NPA state for a loan. Each lender
// reports its own view; Effective is always the worst of all views, which is
// what both books must adopt under the 2025 Directions.
type Classification struct {
	DocType     string            `json:"docType"`
	LoanID      string            `json:"loanID"`
	LenderViews map[string]LenderView `json:"lenderViews"`
	Effective   string            `json:"effective"`
	UpdatedAt   string            `json:"updatedAt"`
	UpdatedBy   string            `json:"updatedBy"`
}

// LenderView is one lender's reported delinquency state.
type LenderView struct {
	DPD      int64  `json:"dpd"`
	Bucket   string `json:"bucket"`
	AsOfDate string `json:"asOfDate"`
}

// Transfer is a TLE (transfer of loan exposure) between REs: proposed by the
// seller, consented by the other original co-lender, accepted by the buyer.
type Transfer struct {
	DocType    string `json:"docType"`
	ID         string `json:"id"`
	LoanID     string `json:"loanID"`
	SellerMSP  string `json:"sellerMSP"`
	BuyerMSP   string `json:"buyerMSP"`
	ConsentMSP string `json:"consentMSP"`
	Units      int64  `json:"units"`
	PricePaise int64  `json:"pricePaise"`
	Status     string `json:"status"`
	ProposedAt string `json:"proposedAt"`
	ResolvedAt string `json:"resolvedAt"`
}

// DLG tracks a default loss guarantee against a CLA. Invocations are capped
// at CapBps of total disbursed under the CLA, enforced in code.
type DLG struct {
	DocType          string `json:"docType"`
	CLAID            string `json:"claID"`
	CapBps           int64  `json:"capBps"`
	CollateralRef    string `json:"collateralRef"`
	InvokedPaise     int64  `json:"invokedPaise"`
	RegisteredAt     string `json:"registeredAt"`
	LastInvokedLoan  string `json:"lastInvokedLoan"`
	LastInvokedAt    string `json:"lastInvokedAt"`
}

// Status values.
const (
	statusActive   = "ACTIVE"
	statusClosed   = "CLOSED"
	statusProposed = "PROPOSED"
	statusConsented = "CONSENTED"
	statusExecuted = "EXECUTED"
	statusRejected = "REJECTED"
)

// Classification buckets, worst last.
const (
	bucketStandard = "STANDARD"
	bucketSMA0     = "SMA-0"
	bucketSMA1     = "SMA-1"
	bucketSMA2     = "SMA-2"
	bucketNPA      = "NPA"
)

var bucketSeverity = map[string]int{
	bucketStandard: 0,
	bucketSMA0:     1,
	bucketSMA1:     2,
	bucketSMA2:     3,
	bucketNPA:      4,
}

// bucketForDPD maps days-past-due to the RBI SMA/NPA bucket.
func bucketForDPD(dpd int64) string {
	switch {
	case dpd <= 0:
		return bucketStandard
	case dpd <= 30:
		return bucketSMA0
	case dpd <= 60:
		return bucketSMA1
	case dpd <= 90:
		return bucketSMA2
	default:
		return bucketNPA
	}
}

// Waterfall component names.
const (
	compFees      = "FEES"
	compInterest  = "INTEREST"
	compPrincipal = "PRINCIPAL"
)
