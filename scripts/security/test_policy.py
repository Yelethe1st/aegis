import copy
import unittest
from check import image_findings


class ImagePolicyTest(unittest.TestCase):
    def setUp(self):
        self.report = {"SchemaVersion": 2, "ArtifactType": "container_image", "Results": [
            {"Type": "gobinary", "Packages": [{"Name": "stdlib", "Version": "test"}]}]}

    def test_inventory_without_findings_passes(self):
        self.assertEqual(image_findings(self.report), [])

    def test_all_high_and_critical_block_even_without_fix(self):
        for severity in ("HIGH", "CRITICAL"):
            for fixed in ("", "2.0.0"):
                with self.subTest(severity=severity, fixed=fixed):
                    report = copy.deepcopy(self.report)
                    report["Results"][0]["Vulnerabilities"] = [{"VulnerabilityID": "CVE-test", "Severity": severity, "FixedVersion": fixed}]
                    self.assertEqual(len(image_findings(report)), 1)

    def test_lower_severity_is_retained_without_blocking(self):
        self.report["Results"][0]["Vulnerabilities"] = [{"VulnerabilityID": "CVE-test", "Severity": "MEDIUM"}]
        self.assertEqual(image_findings(self.report), [])

    def test_invalid_or_empty_reports_fail_closed(self):
        for report in (None, [], {}, {"SchemaVersion": 2, "ArtifactType": "container_image", "Results": []},
                       {"SchemaVersion": 2, "ArtifactType": "container_image", "Results": [{"Type": "gobinary"}]}):
            with self.subTest(report=report), self.assertRaises(ValueError):
                image_findings(report)

    def test_non_list_vulnerabilities_fail_closed(self):
        self.report["Results"][0]["Vulnerabilities"] = {}
        with self.assertRaises(ValueError):
            image_findings(self.report)

    def test_malformed_finding_fails_closed(self):
        self.report["Results"][0]["Vulnerabilities"] = [{"Severity": "surprise"}]
        with self.assertRaises(ValueError):
            image_findings(self.report)


if __name__ == "__main__":
    unittest.main()
