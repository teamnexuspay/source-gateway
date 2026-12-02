#!/usr/bin/env python3
"""Validate every committed ISO 20022 sample against its paired Nexus XSD."""

from pathlib import Path
import sys

from lxml import etree


ROOT = Path(__file__).resolve().parents[2]
SAMPLES = ROOT / "contracts" / "samples"
SCHEMAS = ROOT / "contracts" / "xsd"


def main() -> int:
    invalid = False
    for sample in sorted(SAMPLES.glob("*.xml")):
        stem = sample.name.removesuffix(".xml")
        schema_path = SCHEMAS / f"{stem.split('_', 1)[0]}_Nexus_{stem.rsplit('_', 1)[-1]}.xsd"
        try:
            schema = etree.XMLSchema(etree.parse(str(schema_path)))
            document = etree.parse(str(sample))
        except (OSError, etree.XMLSyntaxError, etree.XMLSchemaParseError) as error:
            print(f"{sample.relative_to(ROOT)}: {error}", file=sys.stderr)
            invalid = True
            continue
        if not schema.validate(document):
            print(f"{sample.relative_to(ROOT)}: {schema.error_log}", file=sys.stderr)
            invalid = True
    if not invalid:
        print(f"validated {len(list(SAMPLES.glob('*.xml')))} ISO 20022 samples")
    return int(invalid)


if __name__ == "__main__":
    raise SystemExit(main())
