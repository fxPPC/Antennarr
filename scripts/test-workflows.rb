# Exercise the actual required check with synthetic GitHub job results.
require 'open3'
require 'yaml'

def jobs(file)
  path = File.expand_path("../.github/workflows/#{file}.yml", __dir__)
  YAML.safe_load(File.read(path), aliases: true).fetch('jobs')
end

source = jobs('source-checks')
gate = source.fetch('test')
abort 'Required status check renamed' unless gate.fetch('name') == 'Source and media tests'
abort 'Missing CI dependency' unless gate.fetch('needs').sort == %w[docs images native upgrades]
step = gate.fetch('steps').last

def exercise(step, event, release, docs, only, expected)
  variables = %w[NATIVE_RESULT UPGRADES_RESULT IMAGES_RESULT]
  env = { 'EVENT' => event, 'RELEASE' => release.to_s, 'DOCS_RESULT' => docs, 'DOCS_ONLY' => only }
  env.update(variables.zip(expected).to_h)
  abort 'Check the status variables' unless env.keys.sort == step.fetch('env').keys.sort
  cases = [env]
  variables.each do |key|
    %w[success skipped failure cancelled].each { |result| cases << env.merge(key => result) }
  end
  cases.uniq.each do |values|
    output, status = Open3.capture2e(values, 'bash', '-e', '-c', step.fetch('run'))
    should_pass = values == env && !%w[failure cancelled].include?(docs)
    abort "Unexpected result for #{values.inspect}: #{output}" unless status.success? == should_pass
  end
end

exercise(step, 'pull_request', false, 'success', 'true', %w[skipped skipped skipped])
exercise(step, 'pull_request', false, 'success', 'false', %w[success success success])
exercise(step, 'push', false, 'failure', '', %w[success success success])
exercise(step, 'push', false, 'cancelled', '', %w[skipped skipped skipped])
exercise(step, 'workflow_dispatch', false, 'skipped', '', %w[success success success])
exercise(step, 'workflow_dispatch', true, 'skipped', '', %w[success success skipped])

release = jobs('release')
publish = release.fetch('publish')
abort 'Missing release approval' unless publish.fetch('environment') == 'release'
%w[preflight verify-source candidate native-apps].each do |job|
  abort "Missing publication gate for #{job}" unless publish.fetch('needs').include?(job) &&
    publish.fetch('if').include?("needs.#{job}.result == 'success'")
end
abort 'Missing native installer condition' unless publish.fetch('if').include?("needs.preflight.outputs.native_apps == 'false'")
puts 'Passed documentation, full, manual, and release gate checks.'
