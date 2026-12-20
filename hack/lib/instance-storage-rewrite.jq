# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

def mark: .metadata.annotations["devicechain.io/storage-rewrite"];
def persisted:
  del(.apiVersion, .modRevision, .metadata.resourceVersion, .metadata.managedFields,
      .metadata.annotations["devicechain.io/storage-rewrite"]);
def names: map(.metadata.name);
def versions: map(.apiVersion | sub("^core.devicechain.io/"; ""));
def insist($check; $why): if $check then . else error($why) end;

(.cut.checkpoint.rewriteID + "/" + (.cut.generation | tostring)) as $mark
| insist(.rewriteExit == 1 and .resumeExit == 0
    and .before.storage == ["v1beta1"] and .before.stored == ["v1beta1"]
    and (.before.objects | names) == ["a-rewrite","b-rewrite"]
    and (.before.objects | versions) == ["v1beta1","v1beta1"]
    and (.before.objects | all(.metadata.uid != null and (.modRevision | type) == "number" and mark == null and
      .spec.imageVersion == "v1.15.0" and .status.version.requested == "v1.15.0"));
    "INSTANCE_STORAGE_BETA_FIXTURE_MISSING")
| insist(.before.crdUID != null and .before.crdUID == .flipped.crdUID
    and .flipped.crdUID == .cut.crdUID and .cut.crdUID == .after.crdUID
    and .flipped.generation == .cut.generation and .cut.generation == .after.generation
    and .before.generation < .flipped.generation
    and .flipped.storage == ["v1"] and .cut.storage == ["v1"] and .after.storage == ["v1"]
    and .flipped.stored == ["v1","v1beta1"] and .cut.stored == ["v1","v1beta1"]
    and .after.stored == ["v1"] and .flipped.objects == .before.objects;
    "INSTANCE_STORAGE_HISTORY_INVALID")
| insist(.cut.checkpoint.state == "rewriting" and .after.checkpoint.state == "complete"
    and .cut.checkpoint.schema == "1" and .cut.checkpoint.origin == null
    and .cut.checkpoint.crdUID == .cut.crdUID
    and .cut.checkpoint.v1ObservedGeneration == (.cut.generation | tostring)
    and (.cut.checkpoint | all(.rewriteID, .clusterUID, .snapshotUID, .snapshotRefHash; type == "string" and length > 0))
    and (.cut.checkpoint | del(.state)) == (.after.checkpoint | del(.state));
    "INSTANCE_STORAGE_CHECKPOINT_NOT_RESUMED")
| insist((.before.objects | map(persisted)) == (.cut.objects | map(persisted))
    and (.before.objects | map(persisted)) == (.after.objects | map(persisted));
    "INSTANCE_STORAGE_OBJECTS_CHANGED")
| insist((.cut.objects | versions) == ["v1","v1beta1"] and (.after.objects | versions) == ["v1","v1"]
    and (.cut.objects | map(mark)) == [$mark,null] and (.after.objects | map(mark)) == [$mark,$mark]
    and .before.objects[0].modRevision != .cut.objects[0].modRevision
    and .before.objects[1] == .cut.objects[1]
    and .cut.objects[0] == .after.objects[0]
    and .cut.objects[1].modRevision != .after.objects[1].modRevision;
    "INSTANCE_STORAGE_INTERRUPTION_NOT_PROVEN")
| true
