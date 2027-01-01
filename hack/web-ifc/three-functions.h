// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
//
// DeviceChain's replacements for three functions of web-ifc 0.79
// (src/cpp/web-ifc/geometry/operations/boolean-utils/math.h), written from the mathematics.
// apply.py puts each section, named by its "//@@" line, where the function of that name was.
// Nothing above the first of those lines goes into web-ifc.

//@@ signOneZero
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// -1, 0 or 1 by the sign of x. Both zeros and NaN give 0.
	static double signOneZero(double x)
	{
		if (x > 0.0)
		{
			return 1.0;
		}
		if (x < 0.0)
		{
			return -1.0;
		}
		return 0.0;
	}

//@@ PlanePlaneIsect
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// The line shared by the planes dot(norm1, x) = d1 and dot(norm2, x) = d2.
	// Its direction is the unit vector along u = norm1 x norm2. Its point is the one nearest the
	// origin, which therefore also satisfies dot(u, x) = 0. Solving those three equations gives
	// x = -(d1 * (u x norm2) + d2 * (norm1 x u)) / |u|^2.
	// Parallel planes have u = 0 and no such line: every component comes out NaN.
	inline PlanePlaneIsectResult PlanePlaneIsect(const glm::dvec3& norm1, double d1, const glm::dvec3& norm2, double d2)
	{
		const glm::dvec3 u = glm::cross(norm1, norm2);
		const double length = glm::length(u);
		PlanePlaneIsectResult line;
		// The order of these operations is part of the result, down to the sign of a zero.
		line.pos = (-d1 * glm::cross(u, norm2) - d2 * glm::cross(norm1, u)) / (length * length);
		line.dir = glm::normalize(u);
		return line;
	}

//@@ DistancePointToLineSegment2D
	// DeviceChain's replacement, MPL 2.0 (https://mozilla.org/MPL/2.0/).
	// The distance from p to the nearest point of the segment from v to w: p is projected onto the
	// line through them, and the parameter of the projection is limited to the segment's [0, 1].
	// A segment of no length is the point v. A parameter that is not a number (infinite input)
	// counts as 1, the end at w.
	static double DistancePointToLineSegment2D(const glm::dvec2& v, const glm::dvec2& w, const glm::dvec2& p)
	{
		const glm::dvec2 along = w - v;
		const double length = glm::distance(v, w);
		const double lengthSquared = length * length;
		if (lengthSquared == 0.0)
		{
			return glm::distance(p, v);
		}
		const double t = std::max(0.0, std::min(1.0, glm::dot(p - v, along) / lengthSquared));
		return glm::distance(p, v + t * along);
	}
