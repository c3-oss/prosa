package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoginDoneSpeaksTheLanguageOfTheBrowser(t *testing.T) {
	require.Contains(t, loginDone(""), "This device is approved.")
	require.Contains(t, loginDone("pt-BR,pt;q=0.9"), `<html lang="pt-BR">`)
	require.Contains(t, loginDone("es"), "Puedes cerrar esta pestaña y volver a la terminal.")
}
