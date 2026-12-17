# Gets jobs from Forgejo 15 or later, such as Codeberg, on a Windows host, as
# forgejo.sh does on the others.
# Settings are SERVICE_URL, SERVICE_TOKEN and SERVICE_SCOPE, which is one of
# orgs/NAME, repos/OWNER/REPO, user or admin.
trap { fail $_ }
. "$PSScriptRoot\lib.ps1"
$header = 'Authorization', "token $(setting SERVICE_TOKEN 'a Forgejo access token')"
$url = (setting SERVICE_URL 'the address of Forgejo').TrimEnd('/')
$scope = setting SERVICE_SCOPE 'orgs/NAME, or another scope'
$runners = "$url/api/v1/$scope/actions/runners"

switch ($args[0]) {
  'start' {
    # The guest's start-forgejo takes this line apart.
    $body = @{ name = $env:TESTPILOT_NAME; ephemeral = $true } | ConvertTo-Json -Compress
    $r = (need (call POST $runners $body) Forgejo).Body | ConvertFrom-Json
    if ($null -eq $r.id -or -not $r.uuid -or -not $r.token) { fail 'Forgejo made no runner' }
    "$($r.id) $($r.uuid) $($r.token) $url $($env:TESTPILOT_LABELS -replace ',', ' ')"
  }
  'stop' {
    # Forgejo would delete a runner in the middle of a job, so ask first.
    $runner = "$runners/$(($env:TESTPILOT_KEY -split ' ')[0])"
    $answer = call GET $runner
    if ($answer.Status -eq 404) { exit 0 }
    if ($answer.Status -ne 200) { fail "Forgejo answered $($answer.Status)" }
    if (-not $env:TESTPILOT_GONE -and ($answer.Body | ConvertFrom-Json).status -eq 'active') { fail 'the runner is busy' }
    $null = need (call DELETE $runner) Forgejo
  }
  'check' {
    $status = (call GET $runners).Status
    # Forgejo says not found for a wrong name, and for Actions turned off.
    if ($status -eq 404) { fail "Forgejo has no runners for $scope. Check the name, and that Actions is turned on there" }
    if ($status -ne 200) { fail "Forgejo answered $status" }
    "Forgejo lets us manage runners for $scope."
  }
  default { fail 'usage: forgejo.ps1 start|stop|check' 2 }
}
