# Gets jobs from GitLab, at gitlab.com or a server of your own, on a Windows
# host, as gitlab.sh does on the others.
# Settings are SERVICE_URL, SERVICE_TOKEN and SERVICE_SCOPE, which is one of
# groups/ID, projects/ID or instance.
trap { fail $_ }
. "$PSScriptRoot\lib.ps1"
$header = 'PRIVATE-TOKEN', (setting SERVICE_TOKEN 'a GitLab access token')
$url = if ($env:SERVICE_URL) { $env:SERVICE_URL.TrimEnd('/') } else { 'https://gitlab.com' }
$api = "$url/api/v4"
$scope = setting SERVICE_SCOPE 'groups/ID, or another scope'
$owner = switch -Wildcard ($scope) {
  'groups/*' { @{ runner_type = 'group_type'; group_id = $scope.Split('/', 2)[1] } }
  'projects/*' { @{ runner_type = 'project_type'; project_id = $scope.Split('/', 2)[1] } }
  'instance' { @{ runner_type = 'instance_type' } }
  default { fail 'SERVICE_SCOPE must be groups/ID, projects/ID or instance' 2 }
}
function create([hashtable]$More) {
  $form = $owner.Clone()
  foreach ($k in $More.Keys) { $form[$k] = $More[$k] }
  (need (call POST "$api/user/runners" $form) GitLab).Body | ConvertFrom-Json
}

switch ($args[0]) {
  'start' {
    # The guest's start-gitlab takes this line apart.
    $r = create @{ run_untagged = 'false'; description = $env:TESTPILOT_NAME; tag_list = $env:TESTPILOT_LABELS }
    if (-not $r.id -or -not $r.token) { fail 'GitLab made no runner' }
    "$($r.id) $($r.token) $url"
  }
  'stop' {
    $runner = "$api/runners/$(($env:TESTPILOT_KEY -split ' ')[0])"
    # GitLab would delete a runner in the middle of a job. So pause it, which
    # keeps new jobs away, and give a request already on its way time to land.
    # Whatever the runner says about itself after that stays true.
    $status = (call PUT $runner @{ paused = 'true' }).Status
    if ($status -eq 404) { exit 0 }
    if ($status -ne 200) { fail "GitLab answered $status" }
    if (-not $env:TESTPILOT_GONE) {
      Start-Sleep 3
      $state = ((need (call GET $runner) GitLab).Body | ConvertFrom-Json).job_execution_status
      if ($state -ne 'idle') { fail 'the runner is busy' }
    }
    $null = need (call DELETE $runner) GitLab
  }
  'check' {
    # Making a runner and deleting it needs no more permission than the rest.
    $id = (create @{ paused = 'true' }).id
    $null = need (call DELETE "$api/runners/$id") GitLab
    "GitLab lets us manage runners for $scope."
  }
  default { fail 'usage: gitlab.ps1 start|stop|check' 2 }
}
