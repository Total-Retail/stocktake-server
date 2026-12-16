# Creates the GitHub environment "stockcount-box" that .github/workflows/stockcount_release.yml
# deploys with: the SSH key as a secret, the box's address and host keys as variables.
# Run it once from a PowerShell where `gh auth status` shows an account with admin rights on
# the repository:
#
#   powershell -ExecutionPolicy Bypass -File deploy\console\setup-github-env.ps1
#
# The key is sent straight from the file to GitHub (gh encrypts it); it is not printed.
param(
    [string]$Repo    = "Total-Retail/stocktake-server",
    [string]$KeyPath = (Join-Path $HOME ".ssh\devtr"),
    [string]$SshHost = "72.60.20.70",
    [string]$SshUser = "dev",
    [string]$SshPort = "22",
    [string]$ConsoleHome = "/home/dev/stockcount"
)
# Native commands are checked by their exit codes ($LASTEXITCODE).
$ErrorActionPreference = "Continue"
$envName = "stockcount-box"

if (-not (Test-Path $KeyPath)) { throw "No SSH key at $KeyPath (pass -KeyPath)" }
gh auth status | Out-Null
if ($LASTEXITCODE -ne 0) { throw "gh is not signed in: run gh auth login" }

Write-Host "Creating the environment $envName on $Repo"
gh api -X PUT "repos/$Repo/environments/$envName" --silent
if ($LASTEXITCODE -ne 0) { throw "Could not create the environment (do you have admin rights on $Repo?)" }

Write-Host "Secret SSH_PRIVATE_KEY from $KeyPath"
# cmd's < sends the file as it is (PowerShell's pipe would change line endings).
cmd /c "gh secret set SSH_PRIVATE_KEY --env $envName --repo $Repo < `"$KeyPath`""
if ($LASTEXITCODE -ne 0) { throw "Setting SSH_PRIVATE_KEY failed" }

# The box's host keys: the ones Maflam's deploy already trusts, else a fresh scan.
$known = gh api "repos/$Repo/environments/maflam-live/variables/SSH_KNOWN_HOSTS" --jq .value 2>$null
if (-not $known) { $known = (ssh-keyscan -H $SshHost 2>$null) -join "`n" }

$vars = [ordered]@{
    SSH_HOST        = $SshHost
    SSH_USER        = $SshUser
    SSH_PORT        = $SshPort
    CONSOLE_HOME    = $ConsoleHome
    SSH_KNOWN_HOSTS = $known
}
foreach ($k in $vars.Keys) {
    Write-Host "Variable $k"
    gh variable set $k --env $envName --repo $Repo --body "$($vars[$k])"
    if ($LASTEXITCODE -ne 0) { throw "Setting $k failed" }
}
Write-Host "Done. Run the release: gh workflow run stockcount_release.yml --repo $Repo"
