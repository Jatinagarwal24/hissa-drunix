package contracts

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hyperledger/fabric-contract-api-go/contractapi"
)

func callerMSP(ctx contractapi.TransactionContextInterface) (string, error) {
	msp, err := ctx.GetClientIdentity().GetMSPID()
	if err != nil {
		return "", fmt.Errorf("failed to read caller MSP ID: %w", err)
	}
	return msp, nil
}

func requireMSP(ctx contractapi.TransactionContextInterface, allowed ...string) (string, error) {
	msp, err := callerMSP(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range allowed {
		if msp == a {
			return msp, nil
		}
	}
	return "", fmt.Errorf("caller %s is not authorised for this transaction (allowed: %v)", msp, allowed)
}

func txTime(ctx contractapi.TransactionContextInterface) (time.Time, error) {
	ts, err := ctx.GetStub().GetTxTimestamp()
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to read tx timestamp: %w", err)
	}
	return time.Unix(ts.Seconds, int64(ts.Nanos)).UTC(), nil
}

func txTimeRFC3339(ctx contractapi.TransactionContextInterface) (string, error) {
	t, err := txTime(ctx)
	if err != nil {
		return "", err
	}
	return t.Format(time.RFC3339), nil
}

func makeKey(ctx contractapi.TransactionContextInterface, objectType string, attrs ...string) (string, error) {
	key, err := ctx.GetStub().CreateCompositeKey(objectType, attrs)
	if err != nil {
		return "", fmt.Errorf("failed to create %s key: %w", objectType, err)
	}
	return key, nil
}

func putJSON(ctx contractapi.TransactionContextInterface, key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("failed to marshal %T: %w", value, err)
	}
	return ctx.GetStub().PutState(key, data)
}

// getJSON loads key into out. Returns (false, nil) when the key is absent.
func getJSON(ctx contractapi.TransactionContextInterface, key string, out any) (bool, error) {
	data, err := ctx.GetStub().GetState(key)
	if err != nil {
		return false, fmt.Errorf("failed to read state %s: %w", key, err)
	}
	if data == nil {
		return false, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return false, fmt.Errorf("failed to unmarshal state %s: %w", key, err)
	}
	return true, nil
}

func emitEvent(ctx contractapi.TransactionContextInterface, name string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal event %s: %w", name, err)
	}
	return ctx.GetStub().SetEvent(name, data)
}

func getCLA(ctx contractapi.TransactionContextInterface, claID string) (*CLA, error) {
	key, err := makeKey(ctx, typeCLA, claID)
	if err != nil {
		return nil, err
	}
	var cla CLA
	found, err := getJSON(ctx, key, &cla)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("CLA %s does not exist", claID)
	}
	return &cla, nil
}

func getLoan(ctx contractapi.TransactionContextInterface, loanID string) (*Loan, error) {
	key, err := makeKey(ctx, typeLoan, loanID)
	if err != nil {
		return nil, err
	}
	var loan Loan
	found, err := getJSON(ctx, key, &loan)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("loan %s does not exist", loanID)
	}
	return &loan, nil
}

func getBalance(ctx contractapi.TransactionContextInterface, loanID, msp string) (int64, error) {
	key, err := makeKey(ctx, typeBalance, loanID, msp)
	if err != nil {
		return 0, err
	}
	var bal Balance
	found, err := getJSON(ctx, key, &bal)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, nil
	}
	return bal.Units, nil
}

func putBalance(ctx contractapi.TransactionContextInterface, loanID, msp string, units int64) error {
	key, err := makeKey(ctx, typeBalance, loanID, msp)
	if err != nil {
		return err
	}
	if units == 0 {
		return ctx.GetStub().DelState(key)
	}
	return putJSON(ctx, key, Balance{DocType: typeBalance, LoanID: loanID, MSP: msp, Units: units})
}

// loanHolders returns all unit holders of a loan sorted by MSP ID, so every
// endorser iterates allocations in the same order.
func loanHolders(ctx contractapi.TransactionContextInterface, loanID string) ([]Balance, error) {
	iter, err := ctx.GetStub().GetStateByPartialCompositeKey(typeBalance, []string{loanID})
	if err != nil {
		return nil, fmt.Errorf("failed to list holders of loan %s: %w", loanID, err)
	}
	defer iter.Close()

	var holders []Balance
	for iter.HasNext() {
		kv, err := iter.Next()
		if err != nil {
			return nil, err
		}
		var bal Balance
		if err := json.Unmarshal(kv.Value, &bal); err != nil {
			return nil, fmt.Errorf("corrupt balance record under loan %s: %w", loanID, err)
		}
		holders = append(holders, bal)
	}
	sort.Slice(holders, func(i, j int) bool { return holders[i].MSP < holders[j].MSP })
	return holders, nil
}

// pairCollection returns the deterministic private data collection name for
// the two lender MSPs of a CLA, independent of argument order.
func pairCollection(mspA, mspB string) string {
	if mspB < mspA {
		mspA, mspB = mspB, mspA
	}
	return "col-" + mspA + "-" + mspB
}
