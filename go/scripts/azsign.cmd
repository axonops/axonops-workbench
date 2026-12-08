@echo off
rem Signs the file in %1 with AzureSignTool and the Key Vault certificate, SHA-256, timestamped
rem (the options release.yml uses). Reads AZURE_TENANT_ID, AZURE_KEY_VAULT_URI,
rem AZURE_KEYVAULT_CERT_NAME and AZ_TOKEN from the environment.
azuresigntool sign -kvt %AZURE_TENANT_ID% -kvu %AZURE_KEY_VAULT_URI% -kvc %AZURE_KEYVAULT_CERT_NAME% -kva %AZ_TOKEN% -fd sha256 -tr http://timestamp.digicert.com -v %1
exit /b %ERRORLEVEL%
